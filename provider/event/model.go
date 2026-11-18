package event

import (
	"time"
)

const (
	OutboxStatusPending = 0 // 待发送
	OutboxStatusSent    = 1 // 已发送
	OutboxStatusFailed  = 2 // 投递失败

	InboxStatusSuccess    = 1 // 消费成功
	InboxStatusFailed     = 2 // 消费失败
	InboxStatusProcessing = 3 // 消费中
)

// OutboxEvent 跨系统可靠事件发件箱模型
type OutboxEvent struct {
	ID        uint64 `gorm:"primaryKey;autoIncrement" json:"id"`
	EventID   string `gorm:"type:varchar(64);not null;uniqueIndex:uk_outbox_event_id;comment:全局唯一事件ID" json:"eventId"`
	EventType string `gorm:"type:varchar(128);not null;index:idx_outbox_event_type;comment:事件类型/主题" json:"eventType"`
	Source    string `gorm:"type:varchar(64);not null;default:'';comment:来源子系统" json:"source"`
	Subject   string `gorm:"type:varchar(128);not null;default:'';comment:业务聚合实体" json:"subject"`
	// 不写死 mediumtext：那是 MySQL 专有类型，PostgreSQL 不认识。
	// 不指定 type 时 GORM 会按数据库选择，MySQL 用 longtext，PostgreSQL 用 text。
	Payload     string     `gorm:"not null;comment:事件载荷 JSON" json:"payload"`
	Headers     string     `gorm:"type:text;comment:元数据 JSON" json:"headers"`
	Status      int8       `gorm:"not null;default:0;index:idx_outbox_status_retry;comment:0=待发送,1=已发送,2=已失败" json:"status"`
	Priority    int8       `gorm:"not null;default:0;index:idx_outbox_priority;comment:0=普通,1=高" json:"priority"`
	RetryCount  int        `gorm:"not null;default:0;comment:重试次数" json:"retryCount"`
	NextRetryAt *time.Time `gorm:"index:idx_outbox_status_retry;comment:下次重试时间" json:"nextRetryAt,omitempty"`
	PublishedAt *time.Time `gorm:"comment:成功发布时间" json:"publishedAt,omitempty"`
	ErrorMsg    string     `gorm:"type:text;comment:失败报错" json:"errorMsg,omitempty"`
	CreatedAt   time.Time  `gorm:"index:idx_outbox_created_at" json:"createdAt"`
	UpdatedAt   time.Time  `json:"updatedAt"`
}

func (OutboxEvent) TableName() string {
	return "owl_outbox_events"
}

// InboxEvent 消费端幂等去重收件箱模型
type InboxEvent struct {
	ID            uint64    `gorm:"primaryKey;autoIncrement" json:"id"`
	EventID       string    `gorm:"type:varchar(64);not null;uniqueIndex:uk_inbox_event_consumer,priority:1;comment:事件ID" json:"eventId"`
	ConsumerGroup string    `gorm:"type:varchar(64);not null;uniqueIndex:uk_inbox_event_consumer,priority:2;comment:消费者组" json:"consumerGroup"`
	Status        int8      `gorm:"not null;default:1;comment:1=成功,2=失败,3=消费中" json:"status"`
	ErrorMsg      string    `gorm:"type:text;comment:失败信息" json:"errorMsg,omitempty"`
	ProcessedAt   time.Time `gorm:"index:idx_inbox_processed_at;comment:消费完成时间" json:"processedAt"`
	CreatedAt     time.Time `json:"createdAt"`
}

func (InboxEvent) TableName() string {
	return "owl_inbox_events"
}
