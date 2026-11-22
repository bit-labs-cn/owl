# Service Provider 与依赖注入

## Service Provider 契约

定义在 `contract/foundation/service_provider.go`：

```go
type ServiceProvider interface {
    Register()               // 注册服务到容器
    Boot()                    // 启动阶段初始化（路由、视图等）
    Conf() map[string]string  // 返回 文件名 -> 默认配置内容，用于生成 conf/ 下文件
    Description() string     // 服务描述
}
```

Provider 结构体同样需要 `app foundation.Application` 字段，框架会通过 `injectAppInstance(serviceProvider)` 注入。

## Register 与 Conf

- **Register()**：在其中通过 `app.Register(func(...) T { ... })`（即 `app.Provide(...)`）向 dig 注册构造函数。其他组件通过依赖该类型自动解析。
- **Conf()**：返回 `map[string]string`，key 为配置文件名（如 `jwt.yaml`），value 为默认内容（模板）。框架首次启动时若 `conf/` 下无该文件则按模板整份写入；**已存在则按模板做双向同步**（`conf.ValidateConfigKeys`）：
  - 模板有、磁盘没有的键：连同注释按模板位置插入。
  - 两边都有的键：**磁盘上的值原样保留**，注释以模板为准（缺的补、不一致的覆盖、模板没有的删掉）。
  - 模板里已不存在的键：从磁盘文件里整段删除（含子节点与注释）。
  - 删除前会把原文件备份到 `conf/.config-backup/`，并把被删项追加记录到 `conf/CONFIG_MIGRATION.md`；**没有发生删除时不创建、也不改动该文件**。
  - 模板与磁盘结构冲突（如模板是映射、磁盘是标量）时保留磁盘值并告警，不擅自改结构。
  - 同步结果与磁盘内容一致时不写文件，因此重复启动是幂等的。

## Boot

所有 SubApp 与 Provider 的 `Register()` 和子应用的 `RegisterRouters()`、`RegisterMenus()`、`Bootstrap()` 执行完后，再统一执行每个 Provider 的 `Boot()`。适合做依赖已就绪的收尾初始化。

框架核心 Provider（`conf` / `log` / `otel` / `event` / `scheduler` / `appconf` / `validator`）与子应用 Provider **放在同一个 `serviceProviders` 列表**里：

- 收集（`NewApp` 阶段的 `registerBaseServiceProviders`）与注册（`newSubApp` 的 `registerProviders`）分开。核心 Provider **只收集、不提前注册**，否则与 `newSubApp` 的统一注册重复，dig 对同一类型返回 `already provided`，被 `Register` 降级成一条 WARN 后丢弃。
- `Boot` 只在这一处循环，列表天然覆盖核心 Provider。**核心 Provider 的 `Boot` 不能省**：`EventServiceProvider.Boot` 负责启动发件箱 Relay，`SchedulerServiceProvider.Boot` 负责同步内置定时任务并启动调度循环；漏掉会让 `owl_outbox_events` 的事件永远停在待发送，或让定时任务不再执行。

## Binds() 组织方式

SubApp 的 `Binds()` 返回的是**构造函数**（如 `NewUserHandle`、`NewUserService`、`NewUserRepository`），不是实例。框架对每个返回值执行 `i.Provide(bind)`，dig 会根据构造函数参数自动解析依赖并构造实例。

推荐顺序：先 Repository，再 Service，再 Handle，这样 Handle 依赖 Service、Service 依赖 Repository 的链可由 dig 自动推导。

示例（与 owl-admin 一致）：

```go
func (i *SubAppAdmin) Binds() []any {
    return []any{
        v1.NewUserHandle,
        v1.NewRoleHandle,
        // ...
        service.NewUserService,
        service.NewRoleService,
        // ...
        repository.NewUserRepository,
        repository.NewRoleRepository,
        // ...
    }
}
```

## 自定义 Provider 示例

可参考 `owl-admin/app/provider/jwt/jwt_service_provider.go`：

- 结构体含 `app foundation.Application`。
- `Register()` 里 `s.app.Register(func(c *conf.Configure) *JWTService { ... })`，从配置读取选项并返回 `*JWTService`。
- `Conf()` 返回 `map[string]string{"jwt.yaml": exampleConf}`，其中 `exampleConf` 可用 `//go:embed jwt.yaml` 嵌入。
- `Boot()` 可为空。

## 完成定义

- 能说明 ServiceProvider 四个方法在生命周期中的调用时机。
- 能说明 Binds() 中应放构造函数而非实例，以及推荐注册顺序。
- 能按 JWT Provider 模式写一个最小自定义 Provider。

## 可靠事件总线（`provider/event`）

`provider/event` 提供跨子系统的可靠事件总线：发送端写 Outbox 发件箱（`owl_outbox_events`），由 `Relay` 投递到 Redis Streams / RabbitMQ；消费端经 Inbox 收件箱（`owl_inbox_events`）幂等去重。两张表由框架在 `runAutoMigrate` 中自动迁移，子系统不用注册。

- **配置**：`conf/event.yaml` 的 `event.driver` 取 `redis` / `rabbitmq` / `memory`；留空按 `rabbitmq > redis > memory` 自动探测。事件的 `Source`、消费组前缀与**默认通道名**都取 `conf/app.yaml` 的 `app-name`；**`app-name` 是必填项**，为空时启动直接报错。
- **应用隔离（重要）**：通道按应用标识隔离，默认 `Redis Stream = owl:stream:events:<app-name>`、`RabbitMQ 交换机 = owl.topic.events:<app-name>`。多个部署共用同一个 Redis / RabbitMQ 时，各自只读写自己那条通道，不会互相看到对方的事件。同一应用的多实例共用一个通道（集群分摊消费），因此 **`app-name` 必须一部署一值**。需要对接历史 key 或把多个部署并到一条通道时，在 `event.yaml` 显式写 `channel`。
- **升级注意**：通道名新增了应用后缀，历史 `owl:stream:events` 里的消息不会被新代码读取。升级时把发件箱里的待发送事件交给新通道投递即可，旧 stream 确认无待处理后可 `DEL owl:stream:events` 清理。
- **接口只有两条路径**：`PublishTx(ctx, tx, *Event) error` 与 `Subscribe(topic, handler, opts...) error`。没有 `Emit` / `Publish` 这类绕过发件箱的即时发布——那样的调用在进程崩溃或中间件不可用时静默丢事件，做不到「至少一次」。
- **发布**：先 `contractEvent.NewEvent(eventType, payload)` 造信封，再把**业务写入与 `PublishTx` 放进同一个 `gorm.DB` 事务**。提交前事件不可见、不会投递；提交后由 Relay 至少投递一次；事务回滚则事件一起消失。业务事务已提交后才需要发的通知（如 CMS 内容变更后的跨子系统提示），用独立事务调 `PublishTx`，保证登记成功即不丢。
- **优先级**：发布时可用 `contractEvent.WithPriority(contractEvent.PriorityHigh)` 标记高优先级事件；未指定时为普通级。Relay、Redis Stream 和 RabbitMQ 队列都会优先开始尚未处理的高优先级事件，正在执行的 handler 不会被中断，也不保证跨实例的全局严格顺序。Redis 高优先级消息写入 `<stream>:high`，RabbitMQ 使用同主题的 `.high` 队列。
- **订阅**：注入 `contractEvent.EventBus` 后直接 `bus.Subscribe(topic, contractEvent.AsHandler(func(ctx context.Context, payload *T) error {...}))`。`AsHandler` 只做 payload 的 JSON 反序列化；幂等去重、链路恢复与 panic 保护由 `Subscribe` 包装的中间件统一处理。**不存在全局监听门面**——监听是普通依赖注入，不要再加一层 `app.Invoke` 反查容器的 `Listen(app, ...)`。payload 会被 JSON 序列化后跨进程投递，**不能带 `context.Context` 这类不可序列化字段**（用 `json:"-"` 排除），链路上下文用 handler 的 `ctx`。
- **消费组必须按主题隔离**：同一个消费组是「竞争消费」语义。`Bus.Subscribe` 会把组名合成 `组前缀.主题`，不同主题绝不共用组；否则消息会被投给错误的订阅协程，再被当作无关主题 ACK 掉，对应监听者静默收不到事件。
- **不要引入第三方进程内事件总线**：`asaskevich/EventBus` 之类的进程内 bus 只在当前进程内存活，重启即丢、多实例收不到，且与发件箱/收件箱不是一套。子应用一律注入 `contractEvent.EventBus`；进程内同步派发不属于可靠事件的适用范围。
- **失败重试**：handler 返回 error 的消息不 ACK，留在 PEL；Redis driver 每 30s 用 `XAUTOCLAIM` 重新认领，累计 5 次仍失败才 ACK 丢弃并记录错误。Inbox 保留失败流水，重试成功后原地更新为成功。
- **运维**：每个应用一条 stream，名称为 `owl:stream:events:<app-name>`。后台「事件总线」菜单（见 `owl-admin/docs/event-bus-console.md`）的「工作台」已展示当前应用标识、实际 Stream key、消费组 `entries-read` / `lag` / `pending`、状态计数、按天趋势与最近失败；「事件记录」可查发件箱 / 收件箱、重投失败事件、按天数清理已完成历史。命令行排查用 `XINFO GROUPS <stream-key>`；历史遗留的共享组（如 `owl-default-group`）用 `XGROUP DESTROY <stream-key> owl-default-group` 清理。
