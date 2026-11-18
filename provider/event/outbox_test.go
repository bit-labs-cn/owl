package event

import (
	"context"
	"testing"
	"time"

	contractEvent "bit-labs.cn/owl/contract/event"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func setupEventDB(t *testing.T) *gorm.DB {
	t.Helper()

	dsn := "file:" + t.Name() + "?mode=memory&cache=shared"
	gdb, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if err := gdb.AutoMigrate(&OutboxEvent{}, &InboxEvent{}); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	return gdb
}

// TestPublishTxKeepsEventAfterCrash 验证发件箱语义：业务事务提交后即使进程立刻崩溃
// （事件还没投递出去），重启后 Relay 仍会把它投递出去，做到至少一次触达。
func TestPublishTxKeepsEventAfterCrash(t *testing.T) {
	gdb := setupEventDB(t)
	driver := NewMemoryDriver()

	// 第一次「进程」：只写发件箱，不启动 Relay，等价于提交后崩溃。
	bus := NewBus(gdb, driver, nil, "test", nil)
	if err := gdb.Transaction(func(tx *gorm.DB) error {
		return bus.PublishTx(context.Background(), tx, mustNewEvent(t, "admin.user.login", map[string]string{"user": "admin"}))
	}); err != nil {
		t.Fatalf("PublishTx: %v", err)
	}

	var pending int64
	if err := gdb.Model(&OutboxEvent{}).Where("status = ?", OutboxStatusPending).Count(&pending).Error; err != nil {
		t.Fatal(err)
	}
	if pending != 1 {
		t.Fatalf("待投递事件数 = %d, 期望 1", pending)
	}

	// 第二次「进程」：重启后 Relay 把遗留事件补投出去。
	received := make(chan string, 1)
	if err := driver.Subscribe(context.Background(), "admin.user.login", "test.admin.user.login", func(ctx context.Context, e *contractEvent.Event) error {
		received <- e.Type
		return nil
	}); err != nil {
		t.Fatalf("Subscribe: %v", err)
	}

	relay := NewRelay(gdb, driver, nil)
	relay.Start()
	defer relay.Stop()
	relay.Notify()

	select {
	case topic := <-received:
		if topic != "admin.user.login" {
			t.Fatalf("收到主题 %s", topic)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("重启后 Relay 未补投发件箱里的事件")
	}

	var sent OutboxEvent
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if err := gdb.Where("event_type = ?", "admin.user.login").First(&sent).Error; err == nil && sent.Status == OutboxStatusSent && sent.PublishedAt != nil {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("投递后状态未更新: status=%d publishedAt=%v", sent.Status, sent.PublishedAt)
}

// TestPublishTxRollbackDiscardsEvent 验证事件与业务数据同生共死：事务回滚不留下待投递事件。
func TestPublishTxRollbackDiscardsEvent(t *testing.T) {
	gdb := setupEventDB(t)
	bus := NewBus(gdb, NewMemoryDriver(), nil, "test", nil)

	wantErr := context.Canceled
	err := gdb.Transaction(func(tx *gorm.DB) error {
		if err := bus.PublishTx(context.Background(), tx, mustNewEvent(t, "admin.user.login", nil)); err != nil {
			return err
		}
		return wantErr
	})
	if err != wantErr {
		t.Fatalf("事务应返回原始错误，得到 %v", err)
	}

	var count int64
	if err := gdb.Model(&OutboxEvent{}).Count(&count).Error; err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("回滚后仍有 %d 条事件", count)
	}
}

func TestRelayDispatchesHighPriorityFirst(t *testing.T) {
	db := setupEventDB(t)
	driver := NewMemoryDriver()
	var order []contractEvent.EventPriority
	if err := driver.Subscribe(context.Background(), "priority.topic", "group", func(ctx context.Context, evt *contractEvent.Event) error {
		order = append(order, evt.Priority)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	bus := NewBus(db, driver, nil, "test", nil)
	for _, priority := range []contractEvent.EventPriority{contractEvent.PriorityNormal, contractEvent.PriorityHigh, contractEvent.PriorityNormal} {
		evt, err := contractEvent.NewEvent("priority.topic", nil, contractEvent.WithPriority(priority))
		if err != nil {
			t.Fatal(err)
		}
		if err := db.Transaction(func(tx *gorm.DB) error { return bus.PublishTx(context.Background(), tx, evt) }); err != nil {
			t.Fatal(err)
		}
	}
	NewRelay(db, driver, nil).flush()
	want := []contractEvent.EventPriority{contractEvent.PriorityHigh, contractEvent.PriorityNormal, contractEvent.PriorityNormal}
	if len(order) != len(want) {
		t.Fatalf("order=%v", order)
	}
	for i := range want {
		if order[i] != want[i] {
			t.Fatalf("order=%v want=%v", order, want)
		}
	}
}

func mustNewEvent(t *testing.T, eventType string, payload any) *contractEvent.Event {
	t.Helper()
	evt, err := contractEvent.NewEvent(eventType, payload)
	if err != nil {
		t.Fatalf("NewEvent: %v", err)
	}
	return evt
}
