package event

import (
	"context"
	"errors"
	"strings"
	"sync"

	contractEvent "bit-labs.cn/owl/contract/event"
)

var errMemoryDriverClosed = errors.New("memory event driver is closed")

type memorySubscription struct {
	topic         string
	consumerGroup string
	handler       contractEvent.EventHandler
}

// MemoryDriver 内存事件驱动 (用于本地单体运行与测试)
type MemoryDriver struct {
	mu            sync.RWMutex
	subscriptions []*memorySubscription
	closed        bool
}

func NewMemoryDriver() *MemoryDriver {
	return &MemoryDriver{
		subscriptions: make([]*memorySubscription, 0),
	}
}

func (m *MemoryDriver) Name() string {
	return "memory"
}

// Target 内存驱动没有外部目的地，返回空串。
func (m *MemoryDriver) Target() string {
	return ""
}

func (m *MemoryDriver) Publish(ctx context.Context, event *contractEvent.Event) error {
	m.mu.RLock()
	if m.closed {
		m.mu.RUnlock()
		return errMemoryDriverClosed
	}

	targets := make([]*memorySubscription, 0)
	for _, sub := range m.subscriptions {
		if matchTopic(sub.topic, event.Type) {
			targets = append(targets, sub)
		}
	}
	m.mu.RUnlock()

	// 同步广播给所有匹配的订阅者
	for _, sub := range targets {
		if err := sub.handler(ctx, event); err != nil {
			return err
		}
	}

	return nil
}

func (m *MemoryDriver) Subscribe(ctx context.Context, topic string, consumerGroup string, handler contractEvent.EventHandler) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.subscriptions = append(m.subscriptions, &memorySubscription{
		topic:         topic,
		consumerGroup: consumerGroup,
		handler:       handler,
	})
	return nil
}

func (m *MemoryDriver) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.closed = true
	m.subscriptions = nil
	return nil
}

// matchTopic 支持简单的通配符匹配 (如 "inspection.*" 或 "#")
func matchTopic(pattern, topic string) bool {
	if pattern == "#" || pattern == topic {
		return true
	}
	pParts := strings.Split(pattern, ".")
	tParts := strings.Split(topic, ".")

	for i := 0; i < len(pParts); i++ {
		if pParts[i] == "#" {
			return true
		}
		if i >= len(tParts) {
			return false
		}
		if pParts[i] != "*" && pParts[i] != tParts[i] {
			return false
		}
	}
	return len(pParts) == len(tParts)
}
