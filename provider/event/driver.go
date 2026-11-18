package event

import (
	"context"

	contractEvent "bit-labs.cn/owl/contract/event"
)

// Driver 底层消息传输驱动接口
type Driver interface {
	// Name 驱动名称
	Name() string

	// Target 返回该驱动实际使用的目的地标识：
	// Redis 为 stream key，RabbitMQ 为交换机名，内存驱动为空。
	Target() string

	// Publish 投递事件到传输通道
	Publish(ctx context.Context, event *contractEvent.Event) error

	// Subscribe 订阅指定主题的事件
	Subscribe(ctx context.Context, topic string, consumerGroup string, handler contractEvent.EventHandler) error

	// Close 释放驱动资源
	Close() error
}
