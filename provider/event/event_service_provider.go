package event

import (
	_ "embed"
	"fmt"
	"strings"

	contractEvent "bit-labs.cn/owl/contract/event"
	"bit-labs.cn/owl/contract/foundation"
	"bit-labs.cn/owl/contract/log"
	"bit-labs.cn/owl/provider/conf"
	"bit-labs.cn/owl/provider/rabbitmq"
	"github.com/redis/go-redis/v9"
	"go.uber.org/dig"
	"gorm.io/gorm"
)

var _ foundation.ServiceProvider = (*EventServiceProvider)(nil)

type EventServiceProvider struct {
	app   foundation.Application
	relay *Relay
}

func (i *EventServiceProvider) Description() string {
	return "跨子系统高可靠事件总线 (Transactional Outbox & Inbox)"
}

type eventBusParams struct {
	dig.In
	Conf     *conf.Configure
	Logger   log.Logger
	DB       *gorm.DB                 `optional:"true"`
	RabbitMQ *rabbitmq.RabbitMQClient `optional:"true"`
	Redis    redis.UniversalClient    `optional:"true"`
}

type eventConfig struct {
	Driver  string `json:"driver"`
	Channel string `json:"channel"`
}

func (i *EventServiceProvider) Register() {
	i.app.Register(func(p eventBusParams) (contractEvent.EventBus, *Bus) {
		// 应用标识决定事件 Source、消费组前缀，以及默认的目的地标识（stream key / 交换机名）
		appName, err := ResolveAppIdentity(p.Conf)
		if err != nil {
			panic(err)
		}

		// stream / channel 显式配置优先，用于把多个部署并到同一条通道（少见），或对接历史 key
		var cfg eventConfig
		if err := p.Conf.GetConfig("event", &cfg); err != nil {
			panic(fmt.Errorf("读取 event 配置失败: %w", err))
		}
		channel := strings.TrimSpace(cfg.Channel)

		// 1. 选择底层 Transport Driver
		var driver Driver

		driverName := strings.ToLower(strings.TrimSpace(cfg.Driver))

		if driverName == "redis" && p.Redis != nil {
			driver = NewRedisDriver(p.Redis, p.Logger, resolveChannel(channel, StreamKeyForApp(appName)))
		} else if (driverName == "rabbitmq" || driverName == "") && p.RabbitMQ != nil {
			driver = NewRabbitMQDriver(p.RabbitMQ, resolveChannel(channel, ExchangeForApp(appName)))
		} else if p.Redis != nil {
			driver = NewRedisDriver(p.Redis, p.Logger, resolveChannel(channel, StreamKeyForApp(appName)))
		} else {
			driver = NewMemoryDriver()
		}

		// 2. 初始化 Relay (若有 DB)
		if p.DB != nil {
			i.relay = NewRelay(p.DB, driver, p.Logger)
		}

		bus := NewBus(p.DB, driver, i.relay, appName, p.Logger)
		return bus, bus
	})
}

// resolveChannel 显式配置优先；为空时用按应用推导出的默认值。
func resolveChannel(configured, fallback string) string {
	if configured != "" {
		return configured
	}
	return fallback
}

// ResolveAppName 读取 conf/app.yaml 的 app-name，读不到或为空时退回 ""。
// 注意：Configure.GetConfig 解析失败时会把目标值写成空串，所以必须先读进临时变量再判空，
// 不能直接 GetConfig("app.name", &appName) 覆盖已初始化的默认值。
func ResolveAppName(c *conf.Configure) string {
	var appConf struct {
		AppName string `json:"app-name"`
	}
	if c != nil {
		if err := c.GetConfig("app", &appConf); err == nil {
			if name := strings.TrimSpace(appConf.AppName); name != "" {
				return name
			}
		}
	}
	return ""
}

// ResolveAppIdentity 返回该部署的应用标识，用于隔离事件通道与消费组。
//
// app-name 是强制的：它同时决定事件 Source、消费组前缀，以及默认的 Stream / 交换机名。
// 留空会让多个应用落进同一条通道、互相读到对方的事件（这正是「应用隔离」要解决的问题），
// 所以这里直接拒绝，而不是猜一个默认值把问题藏起来。
func ResolveAppIdentity(c *conf.Configure) (string, error) {
	name := normalizeAppIdentity(ResolveAppName(c))
	if name == "" {
		return "", fmt.Errorf("conf/app.yaml 的 app-name 未配置：事件总线需要应用标识来隔离 Stream 与消费组，请为该部署设置唯一名称（如 app-name: \"owl-device\"）")
	}
	return name, nil
}

// normalizeAppIdentity 把应用标识收敛成可安全用于 key / 组名的形式：
// 小写，非字母数字与 . _ - 的字符替换为 -，去掉首尾的 -。空串原样返回空串。
func normalizeAppIdentity(name string) string {
	name = strings.ToLower(strings.TrimSpace(name))
	if name == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(name))
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '.', r == '_', r == '-':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
	}
	return strings.Trim(b.String(), "-")
}

// StreamKeyForApp 返回指定应用的 Redis Stream key：每个应用一条 stream，
// 互不读取对方的事件。应用标识由 ResolveAppIdentity 保证非空。
func StreamKeyForApp(appName string) string {
	return DefaultRedisStreamKey + ":" + normalizeAppIdentity(appName)
}

// ExchangeForApp 返回指定应用的 RabbitMQ 交换机名，同样按应用隔离。
func ExchangeForApp(appName string) string {
	return DefaultExchange + ":" + normalizeAppIdentity(appName)
}

func (i *EventServiceProvider) Boot() {
	// 先解析一次 Bus，确保 Driver / Relay 工厂已执行；否则没有监听者的进程里 relay 一直是 nil，
	// Boot 中启动不了中继，Outbox 里的事件会永远停在待发送。
	err := i.app.Invoke(func(l log.Logger, bus *Bus) {
		l.Info("Reliable EventBus booted: app[", bus.AppName(), "] driver[", bus.DriverName(), "] target[", bus.Target(), "]")
	})
	if err != nil {
		panic(err)
	}

	if i.relay != nil {
		i.relay.Start()
	}
}

//go:embed event.yaml
var eventYaml string

func (i *EventServiceProvider) Conf() map[string]string {
	return map[string]string{
		"event.yaml": eventYaml,
	}
}
