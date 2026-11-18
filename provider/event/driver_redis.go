package event

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	contractEvent "bit-labs.cn/owl/contract/event"
	"bit-labs.cn/owl/contract/log"
	"github.com/redis/go-redis/v9"
)

const (
	DefaultRedisStreamKey = "owl:stream:events"
	// DefaultConsumerGroup 未显式指定消费组时的兜底组名
	DefaultConsumerGroup = "owl-default-group"

	// pendingReclaimMinIdle 消费失败的消息空闲多久后重新认领重试
	pendingReclaimMinIdle = 30 * time.Second
	// reclaimBatchSize 单次重新认领的条数
	reclaimBatchSize = 20
	// maxDeliveryAttempts 同一条消息最多投递次数，超过后 ACK 丢弃并记录错误
	maxDeliveryAttempts = 5
)

// RedisDriver 基于 Redis Streams 的轻量高可靠事件驱动
type RedisDriver struct {
	client        redis.UniversalClient
	streamKey     string
	highStreamKey string
	logger        log.Logger
	ctx           context.Context
	cancel        context.CancelFunc
	wg            sync.WaitGroup

	mu       sync.Mutex
	attempts map[string]int
	sequence uint64
}

func NewRedisDriver(client redis.UniversalClient, logger log.Logger, streamKey string) *RedisDriver {
	ctx, cancel := context.WithCancel(context.Background())
	if strings.TrimSpace(streamKey) == "" {
		streamKey = DefaultRedisStreamKey
	}
	return &RedisDriver{
		client:        client,
		streamKey:     streamKey,
		highStreamKey: streamKey + ":high",
		logger:        logger,
		ctx:           ctx,
		cancel:        cancel,
		attempts:      make(map[string]int),
	}
}

func (r *RedisDriver) Name() string {
	return "redis"
}

// Target 返回本驱动使用的 stream key，供管理端展示与实际运维对齐。
func (r *RedisDriver) Target() string {
	return r.streamKey
}

func (r *RedisDriver) Publish(ctx context.Context, event *contractEvent.Event) error {
	data, err := json.Marshal(event)
	if err != nil {
		return err
	}

	stream := r.streamKey
	if event.Priority == contractEvent.PriorityHigh {
		stream = r.highStreamKey
	}
	return r.client.XAdd(ctx, &redis.XAddArgs{
		Stream: stream,
		Values: map[string]interface{}{
			"type": event.Type,
			"data": string(data),
		},
	}).Err()
}

func (r *RedisDriver) Subscribe(ctx context.Context, topic string, consumerGroup string, handler contractEvent.EventHandler) error {
	if consumerGroup == "" {
		consumerGroup = DefaultConsumerGroup
	}

	// 确保消费组存在（从最新位置开始消费，新事件不会被漏掉）
	for _, stream := range []string{r.highStreamKey, r.streamKey} {
		err := r.client.XGroupCreateMkStream(ctx, stream, consumerGroup, "$").Err()
		if err != nil && !strings.Contains(err.Error(), "BUSYGROUP") {
			return fmt.Errorf("create redis stream group error: %w", err)
		}
	}

	consumerName := r.nextConsumerName()

	r.wg.Add(2)
	go r.consume(consumerGroup, consumerName, topic, handler)
	go r.reclaim(consumerGroup, consumerName, topic, handler)

	return nil
}

// consume 持续拉取新消息
func (r *RedisDriver) consume(consumerGroup, consumerName, topic string, handler contractEvent.EventHandler) {
	defer r.wg.Done()

	for r.ctx.Err() == nil {
		entries, err := r.client.XReadGroup(r.ctx, &redis.XReadGroupArgs{
			Group:    consumerGroup,
			Consumer: consumerName,
			Streams:  []string{r.highStreamKey, r.streamKey, ">", ">"},
			Count:    10,
			Block:    2 * time.Second,
		}).Result()

		if err != nil {
			if errors.Is(err, redis.Nil) {
				continue
			}
			if r.ctx.Err() != nil {
				return
			}
			r.logError(fmt.Sprintf("redis stream read group [%s] error: %v", consumerGroup, err))
			time.Sleep(500 * time.Millisecond)
			continue
		}

		for _, stream := range entries {
			for _, msg := range stream.Messages {
				r.handleMessage(consumerGroup, topic, stream.Stream, msg, handler)
			}
		}
	}
}

// reclaim 周期性重新认领本组内因消费失败而滞留在 PEL 的消息并重试
func (r *RedisDriver) reclaim(consumerGroup, consumerName, topic string, handler contractEvent.EventHandler) {
	defer r.wg.Done()

	ticker := time.NewTicker(pendingReclaimMinIdle)
	defer ticker.Stop()

	for {
		select {
		case <-r.ctx.Done():
			return
		case <-ticker.C:
		}

		for _, streamKey := range []string{r.highStreamKey, r.streamKey} {
			start := "0-0"
			for {
				messages, next, err := r.client.XAutoClaim(r.ctx, &redis.XAutoClaimArgs{
					Stream:   streamKey,
					Group:    consumerGroup,
					Consumer: consumerName,
					MinIdle:  pendingReclaimMinIdle,
					Start:    start,
					Count:    reclaimBatchSize,
				}).Result()

				if err != nil {
					if r.ctx.Err() == nil {
						r.logError(fmt.Sprintf("redis stream auto claim [%s] error: %v", consumerGroup, err))
					}
					break
				}

				for _, msg := range messages {
					r.handleMessage(consumerGroup, topic, streamKey, msg, handler)
				}

				if len(messages) == 0 || next == "0-0" {
					break
				}
				start = next
			}
		}
	}
}

// handleMessage 解析并投递给业务处理器；失败的消息不 ACK，留在 PEL 等待重新认领
func (r *RedisDriver) handleMessage(consumerGroup, topic, streamKey string, msg redis.XMessage, handler contractEvent.EventHandler) {
	defer func() {
		if rec := recover(); rec != nil {
			r.logError(fmt.Sprintf("event handler panic on message %s: %v", msg.ID, rec))
		}
	}()

	evt, ok := decodeStreamMessage(msg)
	if !ok {
		// 载荷无法解析的消息重试多少次都不会成功，直接丢弃
		r.logError(fmt.Sprintf("drop unparsable stream message %s from [%s]", msg.ID, consumerGroup))
		r.ack(streamKey, consumerGroup, msg.ID)
		return
	}

	if !matchTopic(topic, evt.Type) {
		// 组内会收到全量事件，非本订阅主题的直接确认丢弃
		r.ack(streamKey, consumerGroup, msg.ID)
		return
	}

	if err := handler(r.ctx, evt); err != nil {
		attempts := r.bumpAttemptForGroup(consumerGroup, msg.ID)
		if attempts >= maxDeliveryAttempts {
			r.logError(fmt.Sprintf("event %s (%s) dropped after %d attempts: %v", evt.ID, evt.Type, attempts, err))
			r.clearAttemptForGroup(consumerGroup, msg.ID)
			r.ack(streamKey, consumerGroup, msg.ID)
			return
		}
		r.logError(fmt.Sprintf("event %s (%s) consume failed, will retry (attempt %d/%d): %v", evt.ID, evt.Type, attempts, maxDeliveryAttempts, err))
		return
	}

	r.clearAttemptForGroup(consumerGroup, msg.ID)
	r.ack(streamKey, consumerGroup, msg.ID)
}

func (r *RedisDriver) ack(streamKey, consumerGroup, messageID string) {
	if err := r.client.XAck(r.ctx, streamKey, consumerGroup, messageID).Err(); err != nil && r.ctx.Err() == nil {
		r.logError(fmt.Sprintf("redis stream ack [%s] message %s error: %v", consumerGroup, messageID, err))
	}
}

func decodeStreamMessage(msg redis.XMessage) (*contractEvent.Event, bool) {
	var raw string
	switch v := msg.Values["data"].(type) {
	case string:
		raw = v
	case []byte:
		raw = string(v)
	default:
		return nil, false
	}

	var evt contractEvent.Event
	if err := json.Unmarshal([]byte(raw), &evt); err != nil {
		return nil, false
	}
	return &evt, true
}

func (r *RedisDriver) bumpAttempt(messageID string) int {
	return r.bumpAttemptForGroup("", messageID)
}

func (r *RedisDriver) bumpAttemptForGroup(group, messageID string) int {
	key := group + "\x00" + messageID
	r.mu.Lock()
	defer r.mu.Unlock()
	r.attempts[key]++
	return r.attempts[key]
}

func (r *RedisDriver) clearAttempt(messageID string) {
	r.clearAttemptForGroup("", messageID)
}

func (r *RedisDriver) clearAttemptForGroup(group, messageID string) {
	key := group + "\x00" + messageID
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.attempts, key)
}

// nextConsumerName 生成稳定的消费者名（主机名 + 进程号 + 序号），避免每次订阅都堆积新的消费者
func (r *RedisDriver) nextConsumerName() string {
	host, err := os.Hostname()
	if err != nil || host == "" {
		host = "owl"
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	r.sequence++
	return fmt.Sprintf("%s-%d-%d", host, os.Getpid(), r.sequence)
}

func (r *RedisDriver) logError(msg string) {
	if r.logger != nil {
		r.logger.Error(msg)
	}
}

func (r *RedisDriver) Close() error {
	r.cancel()
	r.wg.Wait()
	return nil
}
