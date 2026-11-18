package event

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	contractEvent "bit-labs.cn/owl/contract/event"
	"bit-labs.cn/owl/contract/log"
	"bit-labs.cn/owl/provider/otel"
	"gorm.io/gorm"
)

var errInboxInProgress = errors.New("event is already being processed")

const inboxProcessingTimeout = 5 * time.Minute

// WrapWithInboxMiddleware 包装消费者，自动实现：
// 1. OpenTelemetry 链路恢复
// 2. Panic 安全保护
// 3. Inbox 收件箱幂等去重校验
// 4. 消费结果状态记录与重试路由
func WrapWithInboxMiddleware(
	db *gorm.DB,
	consumerGroup string,
	logger log.Logger,
	handler contractEvent.EventHandler,
) contractEvent.EventHandler {
	return func(ctx context.Context, e *contractEvent.Event) (err error) {
		// 1. 还原链路上下文 (Trace Context)
		if e.Headers != nil {
			headerMap := make(map[string]interface{}, len(e.Headers))
			for k, v := range e.Headers {
				headerMap[k] = v
			}
			ctx = otel.ExtractHeaders(ctx, headerMap)
		}

		// 2. Panic 安全恢复
		defer func() {
			if r := recover(); r != nil {
				err = fmt.Errorf("event handler panic on event %s: %v", e.ID, r)
				if db != nil {
					_ = db.WithContext(ctx).Model(&InboxEvent{}).
						Where("event_id = ? AND consumer_group = ? AND status = ?", e.ID, consumerGroup, InboxStatusProcessing).
						Updates(map[string]any{"status": InboxStatusFailed, "error_msg": err.Error(), "processed_at": time.Now()}).Error
				}
				if logger != nil {
					logger.Error(err)
				}
			}
		}()

		// 如果没有数据库连接或尚未迁移收件箱表，直接执行
		if db == nil || !db.Migrator().HasTable(&InboxEvent{}) {
			return handler(ctx, e)
		}

		// 3. 原子认领：先写入 processing，避免并发消费者同时执行业务。
		var existing InboxEvent
		findErr := db.WithContext(ctx).
			Where("event_id = ? AND consumer_group = ?", e.ID, consumerGroup).
			First(&existing).Error

		if findErr == nil && existing.Status == InboxStatusSuccess {
			// 已经消费成功过，触发幂等跳过，直接返回 nil
			if logger != nil {
				logger.Warning(fmt.Sprintf("Event %s already processed by %s, idempotent skipped", e.ID, consumerGroup))
			}
			return nil
		}
		if findErr == nil && existing.Status == InboxStatusProcessing {
			if existing.ProcessedAt.After(time.Now().Add(-inboxProcessingTimeout)) {
				return errInboxInProgress
			}
			findErr = gorm.ErrRecordNotFound
		}

		now := time.Now()
		claimed := false
		if findErr == nil {
			result := db.WithContext(ctx).Model(&InboxEvent{}).
				Where("event_id = ? AND consumer_group = ? AND status = ?", e.ID, consumerGroup, InboxStatusFailed).
				Updates(map[string]any{"status": InboxStatusProcessing, "error_msg": "", "processed_at": now})
			claimed = result.Error == nil && result.RowsAffected == 1
		} else if errors.Is(findErr, gorm.ErrRecordNotFound) {
			claim := &InboxEvent{EventID: e.ID, ConsumerGroup: consumerGroup, Status: InboxStatusProcessing, CreatedAt: now, ProcessedAt: now}
			createErr := db.WithContext(ctx).Create(claim).Error
			if createErr == nil {
				claimed = true
			} else if isDuplicateKeyError(createErr) {
				return errInboxInProgress
			} else {
				return createErr
			}
		}
		if !claimed {
			return errInboxInProgress
		}

		// 执行真正的业务逻辑（首次消费，或上次失败后重试）
		bizErr := handler(ctx, e)

		status := int8(InboxStatusSuccess)
		errMsg := ""
		if bizErr != nil {
			status = InboxStatusFailed
			errMsg = bizErr.Error()
		}

		updateErr := db.WithContext(ctx).Model(&InboxEvent{}).
			Where("event_id = ? AND consumer_group = ? AND status = ?", e.ID, consumerGroup, InboxStatusProcessing).
			Updates(map[string]any{"status": status, "error_msg": errMsg, "processed_at": time.Now()}).Error
		if updateErr != nil && bizErr == nil {
			return updateErr
		}
		return bizErr
	}
}

// isDuplicateKeyError 判断是否唯一键冲突（不同数据库驱动文案不一致，这里统一兜底）
func isDuplicateKeyError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, gorm.ErrDuplicatedKey) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "duplicate") ||
		strings.Contains(msg, "unique constraint") ||
		strings.Contains(msg, "unique violation")
}
