package event

import (
	"context"
	"fmt"
	"testing"
	"time"

	contractEvent "bit-labs.cn/owl/contract/event"
	"github.com/redis/go-redis/v9"
)

// TestRedisBusTopicIsolation 复现并防止「多主题共用一个消费组导致消息被互相吞掉」的回归。
// 依赖本机 Redis，未启动时自动跳过。
func TestRedisBusTopicIsolation(t *testing.T) {
	client := redis.NewClient(&redis.Options{Addr: "127.0.0.1:6379"})
	defer client.Close()

	pingCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := client.Ping(pingCtx).Err(); err != nil {
		t.Skipf("本机 Redis 不可用，跳过集成测试: %v", err)
	}

	streamKey := fmt.Sprintf("owl:test:events:%d", time.Now().UnixNano())
	defer client.Del(context.Background(), streamKey)

	driver := NewRedisDriver(client, nil, streamKey)
	defer driver.Close()

	bus := NewBus(nil, driver, nil, "owl", nil)

	topics := []string{"admin.user.login", "admin.user.role_assigned", "admin.role.menu_assigned"}
	received := make(chan string, len(topics))

	for _, topic := range topics {
		topic := topic
		if err := bus.Subscribe(topic, func(ctx context.Context, e *contractEvent.Event) error {
			received <- e.Type
			return nil
		}); err != nil {
			t.Fatalf("订阅主题 %s 失败: %v", topic, err)
		}
	}

	// 等消费组创建完成，避免事件先于组写入
	time.Sleep(300 * time.Millisecond)

	for _, topic := range topics {
		evt, err := contractEvent.NewEvent(topic, map[string]any{"topic": topic})
		if err != nil {
			t.Fatalf("构造事件 %s 失败: %v", topic, err)
		}
		// 直连驱动投递：本用例验证的是「多主题各自都能收到」，
		// 发件箱到驱动的投递链路由 Relay 的单元测试覆盖。
		if err := driver.Publish(context.Background(), evt); err != nil {
			t.Fatalf("投递事件 %s 失败: %v", topic, err)
		}
	}

	seen := make(map[string]bool, len(topics))
	deadline := time.After(8 * time.Second)
	for len(seen) < len(topics) {
		select {
		case topic := <-received:
			seen[topic] = true
		case <-deadline:
			t.Fatalf("监听者未收到全部事件，已收到: %v", seen)
		}
	}

	for _, topic := range topics {
		if !seen[topic] {
			t.Fatalf("主题 %s 的事件未被消费: %v", topic, seen)
		}
	}
}

// TestComposeConsumerGroup 校验消费组按主题隔离且不超列宽
func TestComposeConsumerGroup(t *testing.T) {
	if got := composeConsumerGroup("owl", "admin.user.login"); got != "owl.admin.user.login" {
		t.Fatalf("消费组拼接结果异常: %s", got)
	}
	// appName 为空已被 NewBus 拦截，这里只校验带前缀时的正常拼接
	if got := composeConsumerGroup("owl-admin", "admin.user.login"); got != "owl-admin.admin.user.login" {
		t.Fatalf("消费组拼接结果异常: %s", got)
	}

	longTopic := "very.long.topic." + fmt.Sprintf("%0120d", 7)
	got := composeConsumerGroup("owl-admin", longTopic)
	if len(got) > maxConsumerGroupLen {
		t.Fatalf("消费组超长(%d): %s", len(got), got)
	}
}
