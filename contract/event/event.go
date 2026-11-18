package event

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"
)

// Event 标准跨子系统事件信封 (基于 CloudEvents 规范)
type Event struct {
	ID        string            `json:"id"`                 // 全局唯一事件 ID (雪花ID或UUID)
	Type      string            `json:"type"`               // 事件主题/路由键，如 "inspection.issue.reported"
	Source    string            `json:"source"`             // 发送方子系统，如 "owl-inspection"
	Subject   string            `json:"subject"`            // 业务实体主键，如 "issue:1001"
	Timestamp time.Time         `json:"timestamp"`          // 产生时间
	Payload   []byte            `json:"payload"`            // 业务数据载荷 JSON 字节
	Headers   map[string]string `json:"headers"`            // 元数据 (包含 traceparent, tenant_id 等)
	Priority  EventPriority     `json:"priority,omitempty"` // 事件优先级
}

// EventPriority controls scheduling order for events waiting to be processed.
type EventPriority uint8

const (
	PriorityNormal EventPriority = iota
	PriorityHigh
)

// Valid reports whether the priority is supported by the event bus.
func (p EventPriority) Valid() bool { return p == PriorityNormal || p == PriorityHigh }

// EventHandler 消费者原始处理函数
type EventHandler func(ctx context.Context, event *Event) error

// AsHandler 把强类型处理函数适配成 EventHandler：负责把 payload 反序列化为 T。
//
// 监听方自己注入 EventBus 后直接 Subscribe，不需要任何全局门面：
//
//	bus.Subscribe("admin.user.login", contractEvent.AsHandler(func(ctx context.Context, evt *LoginSuccessEvent) error { ... }))
//
// 传给 fn 的 payload 永远非 nil（空载荷时是其零值），因此 handler 里不需要再判空；
// 幂等去重、链路恢复与 panic 保护由 Bus.Subscribe 包装的中间件统一处理。
func AsHandler[T any](fn func(ctx context.Context, payload *T) error) EventHandler {
	return func(ctx context.Context, event *Event) error {
		payload := new(T)
		if len(event.Payload) > 0 {
			if err := json.Unmarshal(event.Payload, payload); err != nil {
				return fmt.Errorf("unmarshal event %s payload error: %w", event.ID, err)
			}
		}
		return fn(ctx, payload)
	}
}

// EventOptions 发布选项
type EventOptions struct {
	Subject  string
	Source   string
	Headers  map[string]string
	Priority EventPriority
}

type EventOption func(*EventOptions)

func WithSubject(subject string) EventOption {
	return func(o *EventOptions) {
		o.Subject = subject
	}
}

func WithSource(source string) EventOption {
	return func(o *EventOptions) {
		o.Source = source
	}
}

func WithHeaders(headers map[string]string) EventOption {
	return func(o *EventOptions) {
		o.Headers = headers
	}
}

// WithPriority sets the scheduling priority of an event.
func WithPriority(priority EventPriority) EventOption {
	return func(o *EventOptions) { o.Priority = priority }
}

// NewEvent 构造待投递的事件信封：payload 自动序列化为 JSON。
// 调用方拿到后交给 EventBus.PublishTx，在业务事务里写入发件箱。
func NewEvent(eventType string, payload any, opts ...EventOption) (*Event, error) {
	eventType = strings.TrimSpace(eventType)
	if eventType == "" {
		return nil, fmt.Errorf("event type is required")
	}

	var body []byte
	switch p := payload.(type) {
	case nil:
	case []byte:
		body = p
	case string:
		body = []byte(p)
	default:
		encoded, err := json.Marshal(payload)
		if err != nil {
			return nil, fmt.Errorf("marshal event payload error: %w", err)
		}
		body = encoded
	}

	opt := &EventOptions{}
	for _, o := range opts {
		o(opt)
	}
	if !opt.Priority.Valid() {
		return nil, fmt.Errorf("invalid event priority %d", opt.Priority)
	}

	return &Event{
		Type:      eventType,
		Source:    opt.Source,
		Subject:   opt.Subject,
		Timestamp: time.Now(),
		Payload:   body,
		Headers:   opt.Headers,
		Priority:  opt.Priority,
	}, nil
}

// SubscribeOptions 订阅选项
type SubscribeOptions struct {
	ConsumerGroup string        // 消费者组标识（默认当前子系统名）
	Concurrency   int           // 消费并发度
	MaxRetry      int           // 最大重试次数
	RetryBackoff  time.Duration // 重试间隔
}

type SubscribeOption func(*SubscribeOptions)

func WithConsumerGroup(group string) SubscribeOption {
	return func(o *SubscribeOptions) {
		o.ConsumerGroup = group
	}
}

func WithConcurrency(c int) SubscribeOption {
	return func(o *SubscribeOptions) {
		o.Concurrency = c
	}
}

func WithMaxRetry(r int) SubscribeOption {
	return func(o *SubscribeOptions) {
		o.MaxRetry = r
	}
}

func WithRetryBackoff(d time.Duration) SubscribeOption {
	return func(o *SubscribeOptions) {
		o.RetryBackoff = d
	}
}

// EventBus 统一跨子系统事件门面接口。
//
// 只保留两条路径：PublishTx 在业务事务里写发件箱，Subscribe 消费并由收件箱幂等。
// 不再提供绕过发件箱的即时发布——那类调用在进程崩溃或消息中间件不可用时会静默丢事件，
// 与「至少一次触达」的目标冲突。
type EventBus interface {
	// PublishTx 在业务事务中写入 Outbox 发件箱：与业务数据同生共死，
	// 提交后由 Relay 至少一次投递，消费端由 Inbox 幂等去重。
	PublishTx(ctx context.Context, tx *gorm.DB, event *Event) error

	// Subscribe 订阅指定主题的事件
	Subscribe(topic string, handler EventHandler, opts ...SubscribeOption) error
}
