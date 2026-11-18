package event

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	contractEvent "bit-labs.cn/owl/contract/event"
	"bit-labs.cn/owl/provider/rabbitmq"
	"github.com/streadway/amqp"
)

const (
	DefaultExchange = "owl.topic.events"
	DefaultDLX      = "owl.topic.events.dlx"
	DefaultDLQ      = "owl.q.dlq"
)

// RabbitMQDriver 基于 RabbitMQ 的高可用生产级事件驱动
type RabbitMQDriver struct {
	client   *rabbitmq.RabbitMQClient
	exchange string
}

func NewRabbitMQDriver(client *rabbitmq.RabbitMQClient, exchange string) *RabbitMQDriver {
	if strings.TrimSpace(exchange) == "" {
		exchange = DefaultExchange
	}
	return &RabbitMQDriver{
		client:   client,
		exchange: exchange,
	}
}

func (d *RabbitMQDriver) Name() string {
	return "rabbitmq"
}

// Target 返回本驱动使用的交换机名，供管理端展示。
func (d *RabbitMQDriver) Target() string {
	return d.exchange
}

func (d *RabbitMQDriver) Publish(ctx context.Context, event *contractEvent.Event) error {
	body, err := json.Marshal(event)
	if err != nil {
		return fmt.Errorf("marshal event error: %w", err)
	}

	// 声明持久化 Topic 交换机
	if err := d.client.DeclareExchange(d.exchange, "topic"); err != nil {
		return fmt.Errorf("declare exchange error: %w", err)
	}

	routingKey := event.Type
	if event.Priority == contractEvent.PriorityHigh {
		routingKey += ".high"
	}
	return d.client.PublishContextPriority(ctx, d.exchange, routingKey, body, uint8(event.Priority))
}

func (d *RabbitMQDriver) Subscribe(ctx context.Context, topic string, consumerGroup string, handler contractEvent.EventHandler) error {
	if consumerGroup == "" {
		consumerGroup = "default"
	}
	queueName := fmt.Sprintf("owl.q.%s", consumerGroup)
	highQueueName := queueName + ".high"

	// 声明交换机
	if err := d.client.DeclareExchange(d.exchange, "topic"); err != nil {
		return fmt.Errorf("declare exchange error: %w", err)
	}

	// 声明持久化队列
	if _, err := d.client.DeclareQueue(queueName); err != nil {
		return fmt.Errorf("declare queue error: %w", err)
	}
	if _, err := d.client.DeclarePriorityQueue(highQueueName, 1); err != nil {
		return fmt.Errorf("declare high priority queue error: %w", err)
	}

	// 绑定队列到路由键
	if err := d.client.BindQueue(queueName, topic, d.exchange); err != nil {
		return fmt.Errorf("bind queue error: %w", err)
	}
	if err := d.client.BindQueue(highQueueName, topic+".high", d.exchange); err != nil {
		return fmt.Errorf("bind high priority queue error: %w", err)
	}

	// 启动监听消费
	consumeHandler := func(c context.Context, delivery amqp.Delivery) {
		var evt contractEvent.Event
		if err := json.Unmarshal(delivery.Body, &evt); err != nil {
			_ = delivery.Nack(false, false)
			return
		}

		if err := handler(c, &evt); err != nil {
			_ = delivery.Nack(false, true)
			return
		}

		_ = delivery.Ack(false)
	}
	return d.client.ConsumePriority(highQueueName, queueName, consumeHandler)
}

func (d *RabbitMQDriver) Close() error {
	return nil
}
