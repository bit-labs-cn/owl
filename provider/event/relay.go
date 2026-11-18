package event

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"time"

	contractEvent "bit-labs.cn/owl/contract/event"
	"bit-labs.cn/owl/contract/log"
	"gorm.io/gorm"
)

// Relay 事务发件箱后台投递中继引擎
type Relay struct {
	db       *gorm.DB
	driver   Driver
	logger   log.Logger
	notifyCh chan struct{}
	ctx      context.Context
	cancel   context.CancelFunc
	mu       sync.Mutex
	wg       sync.WaitGroup
}

func NewRelay(db *gorm.DB, driver Driver, logger log.Logger) *Relay {
	ctx, cancel := context.WithCancel(context.Background())
	return &Relay{
		db:       db,
		driver:   driver,
		logger:   logger,
		notifyCh: make(chan struct{}, 1),
		ctx:      ctx,
		cancel:   cancel,
	}
}

// Notify 事务提交后毫秒级唤醒 Relay 发送
func (r *Relay) Notify() {
	select {
	case r.notifyCh <- struct{}{}:
	default:
	}
}

// Start 启动后台守护协程
func (r *Relay) Start() {
	r.wg.Add(1)
	go r.loop()
}

// Stop 停止中继器
func (r *Relay) Stop() {
	r.cancel()
	r.wg.Wait()
}

func (r *Relay) loop() {
	defer r.wg.Done()
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-r.ctx.Done():
			return
		case <-r.notifyCh:
			r.flush()
		case <-ticker.C:
			r.flush()
		}
	}
}

// flush 扫描并批量投递 pending 事件
func (r *Relay) flush() {
	if r.db == nil || r.driver == nil {
		return
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	var events []OutboxEvent
	now := time.Now()
	err := r.db.WithContext(r.ctx).
		Where("status = ? AND (next_retry_at IS NULL OR next_retry_at <= ?)", OutboxStatusPending, now).
		Order("priority DESC").Order("id ASC").
		Limit(50).
		Find(&events).Error

	if err != nil || len(events) == 0 {
		return
	}

	for _, row := range events {
		var headers map[string]string
		if row.Headers != "" {
			_ = json.Unmarshal([]byte(row.Headers), &headers)
		}

		evt := &contractEvent.Event{
			ID:        row.EventID,
			Type:      row.EventType,
			Source:    row.Source,
			Subject:   row.Subject,
			Timestamp: row.CreatedAt,
			Payload:   []byte(row.Payload),
			Headers:   headers,
			Priority:  contractEvent.EventPriority(row.Priority),
		}

		pubErr := r.driver.Publish(r.ctx, evt)
		if pubErr == nil {
			publishedAt := time.Now()
			_ = r.db.WithContext(r.ctx).Model(&OutboxEvent{}).
				Where("id = ?", row.ID).
				Updates(map[string]interface{}{
					"status":       OutboxStatusSent,
					"published_at": publishedAt,
					"error_msg":    "",
					"updated_at":   publishedAt,
				}).Error
		} else {
			retryCount := row.RetryCount + 1
			status := OutboxStatusPending
			var nextRetry *time.Time

			if retryCount >= 5 {
				status = OutboxStatusFailed
				if r.logger != nil {
					r.logger.Error("Outbox event ", row.EventID, " reached max retries: ", pubErr)
				}
			} else {
				// 指数退避 (1s, 2s, 4s, 8s...)
				t := time.Now().Add(time.Duration(1<<retryCount) * time.Second)
				nextRetry = &t
			}

			_ = r.db.WithContext(r.ctx).Model(&OutboxEvent{}).
				Where("id = ?", row.ID).
				Updates(map[string]interface{}{
					"status":        status,
					"retry_count":   retryCount,
					"next_retry_at": nextRetry,
					"error_msg":     fmt.Sprintf("%v", pubErr),
					"updated_at":    time.Now(),
				}).Error
		}
	}
}
