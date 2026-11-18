package event

import (
	"context"
	"crypto/sha1"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	contractEvent "bit-labs.cn/owl/contract/event"
	"bit-labs.cn/owl/contract/log"
	"bit-labs.cn/owl/provider/otel"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

const (
	// maxConsumerGroupLen 消费组名最大长度，需与 InboxEvent.ConsumerGroup 列宽 (varchar(64)) 保持一致
	maxConsumerGroupLen = 64
)

var _ contractEvent.EventBus = (*Bus)(nil)

// Bus 跨系统可靠事件总线核心实现
type Bus struct {
	db      *gorm.DB
	driver  Driver
	relay   *Relay
	appName string
	logger  log.Logger
}

func NewBus(db *gorm.DB, driver Driver, relay *Relay, appName string, logger log.Logger) *Bus {
	if strings.TrimSpace(appName) == "" {
		panic("app name is required")
	}
	return &Bus{
		db:      db,
		driver:  driver,
		relay:   relay,
		appName: appName,
		logger:  logger,
	}
}

// AppName 返回事件总线使用的应用标识：事件的默认 Source 与消费组前缀都由它决定。
func (b *Bus) AppName() string {
	if b == nil {
		return ""
	}
	return b.appName
}

// Target 返回当前驱动的目的地标识（Redis 为 stream key，RabbitMQ 为交换机名，内存驱动为空）。
// 管理端据此展示「这一条通道到底写到了哪里」，避免和实际 key 对不上。
func (b *Bus) Target() string {
	if b == nil || b.driver == nil {
		return ""
	}
	return b.driver.Target()
}

// DriverName 返回当前实际使用的底层驱动名（memory / redis / rabbitmq）。
// 供管理端展示运行概况；未初始化或未选择驱动时返回空串。
func (b *Bus) DriverName() string {
	if b == nil || b.driver == nil {
		return ""
	}
	return b.driver.Name()
}

// PublishTx 核心事务发布：在当前业务 gorm.DB 事务中写入 Outbox 发件箱。
// 事件与业务数据同生共死：事务回滚则事件一起回滚，事务提交则 Relay 必定至少投递一次。
func (b *Bus) PublishTx(ctx context.Context, tx *gorm.DB, e *contractEvent.Event) error {
	if tx == nil {
		return fmt.Errorf("PublishTx requires a non-nil *gorm.DB transaction")
	}
	if e == nil {
		return fmt.Errorf("PublishTx requires a non-nil event")
	}
	if !e.Priority.Valid() {
		return fmt.Errorf("invalid event priority %d", e.Priority)
	}

	b.prepareEvent(ctx, e)

	headerJSON, _ := json.Marshal(e.Headers)
	row := &OutboxEvent{
		EventID:   e.ID,
		EventType: e.Type,
		Source:    e.Source,
		Subject:   e.Subject,
		Payload:   string(e.Payload),
		Headers:   string(headerJSON),
		Status:    OutboxStatusPending,
		Priority:  int8(e.Priority),
		CreatedAt: e.Timestamp,
		UpdatedAt: e.Timestamp,
	}

	if err := tx.WithContext(ctx).Create(row).Error; err != nil {
		return fmt.Errorf("write outbox event failed: %w", err)
	}

	// 事务写入成功后，尝试唤醒 Relay 快速投递
	if b.relay != nil {
		b.relay.Notify()
	}

	return nil
}

// Subscribe 订阅指定主题的事件（自动包装 Inbox 幂等中间件）
func (b *Bus) Subscribe(topic string, handler contractEvent.EventHandler, opts ...contractEvent.SubscribeOption) error {
	options := &contractEvent.SubscribeOptions{
		ConsumerGroup: b.appName,
	}
	for _, opt := range opts {
		opt(options)
	}

	// 消费组必须按主题隔离：Redis Streams 的分组与 RabbitMQ 的队列都是「竞争消费」语义，
	// 多个主题共用一个组时，消息会在组内随机投给某一个消费者协程，
	// 拿到不匹配主题的协程会把消息 ACK 掉，导致对应监听者永远收不到事件。
	options.ConsumerGroup = composeConsumerGroup(options.ConsumerGroup, topic)

	// 自动套上 Inbox 幂等去重与链路追踪中间件
	wrappedHandler := WrapWithInboxMiddleware(b.db, options.ConsumerGroup, b.logger, handler)

	if b.driver == nil {
		return fmt.Errorf("event driver is not initialized")
	}

	return b.driver.Subscribe(context.Background(), topic, options.ConsumerGroup, wrappedHandler)
}

// composeConsumerGroup 拼出「组前缀.主题」形式的消费组：
// 同一主题在多实例间共享一个组（水平扩容即分摊消费），不同主题之间互不抢占消息。
func composeConsumerGroup(base, topic string) string {
	base = strings.TrimSpace(base)

	group := base + "." + topic
	if len(group) <= maxConsumerGroupLen {
		return group
	}

	// 超长时保留前缀并用主题摘要兜底，避免超出 InboxEvent.ConsumerGroup 的列宽
	sum := sha1.Sum([]byte(base + "\x00" + topic))
	suffix := fmt.Sprintf(".%x", sum[:4])
	if maxBase := maxConsumerGroupLen - len(suffix); len(base) > maxBase {
		base = base[:maxBase]
	}
	return base + suffix
}

func (b *Bus) prepareEvent(ctx context.Context, e *contractEvent.Event) {
	if e.ID == "" {
		e.ID = uuid.New().String()
	}
	if e.Timestamp.IsZero() {
		e.Timestamp = time.Now()
	}
	if e.Source == "" {
		e.Source = b.appName
	}
	if e.Headers == nil {
		e.Headers = make(map[string]string)
	}

	// 注入链路上下文
	carrier := make(map[string]interface{})
	for k, v := range e.Headers {
		carrier[k] = v
	}
	carrier = otel.InjectHeaders(ctx, carrier)
	for k, v := range carrier {
		if s, ok := v.(string); ok {
			e.Headers[k] = s
		}
	}
}
