package event

import (
	"context"
	"testing"
	"time"

	contractEvent "bit-labs.cn/owl/contract/event"
	"gorm.io/gorm"
)

// TestRelayDispatchesPendingOnStart 模拟线上现象：发件箱里已有 pending 事件，
// Relay 启动后必须把它们投递出去（对应 EventServiceProvider.Boot 启动 Relay 的那一步）。
func TestRelayPendingDispatchedAfterStart(t *testing.T) {
	gdb := setupEventDB(t)
	driver := NewMemoryDriver()

	// 先写 3 条 pending，模拟改配置/重启前积压的事件
	for i := 0; i < 3; i++ {
		if err := gdb.Transaction(func(tx *gorm.DB) error {
			return NewBus(gdb, driver, nil, "test", nil).PublishTx(context.Background(), tx, mustNewEvent(t, "admin.user.role_assigned", map[string]int{"i": i}))
		}); err != nil {
			t.Fatal(err)
		}
	}

	got := make(chan struct{}, 3)
	if err := driver.Subscribe(context.Background(), "admin.user.role_assigned", "test.admin.user.role_assigned", func(ctx context.Context, e *contractEvent.Event) error {
		got <- struct{}{}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	relay := NewRelay(gdb, driver, nil)
	relay.Start()
	defer relay.Stop()

	deadline := time.After(6 * time.Second)
	for i := 0; i < 3; i++ {
		select {
		case <-got:
		case <-deadline:
			t.Fatalf("只投递了 %d/3 条积压事件", i)
		}
	}

	var pending int64
	_ = gdb.Model(&OutboxEvent{}).Where("status = ?", OutboxStatusPending).Count(&pending).Error
	if pending != 0 {
		t.Fatalf("仍有 %d 条待发送", pending)
	}
}
