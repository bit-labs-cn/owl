# 定时任务

框架内置的定时任务引擎（`provider/scheduler`）负责两件事：

- 让子系统在代码里登记任务（内置任务），由框架统一排期与执行。
- 让管理员在后台创建 HTTP / Shell 任务（自定义任务），无需改代码。

管理界面在 owl-admin 的「系统管理 → 定时任务」，接口与操作说明见 owl-admin 的 `docs/scheduler-console.md`。

## 一、子系统登记内置任务

`SubApp` 实现可选接口 `contract/scheduler.Registrar` 即可登记任务：

```go
import (
    "context"

    schedulerContract "bit-labs.cn/owl/contract/scheduler"
)

func (s *SubAppCms) RegisterJobs() []schedulerContract.Job {
    var articleSvc *service.ArticleService
    _ = s.app.Invoke(func(svc *service.ArticleService) { articleSvc = svc })

    return []schedulerContract.Job{{
        Key:         "publish-due-article",
        Name:        "发布到点文章",
        Description: "把到达发布时间的文章置为已发布",
        Cron:        "*/5 * * * *",
        Timezone:    "Asia/Shanghai",
        Timeout:     2 * time.Minute,
        MaxAttempts: 3,
        RetryBackoff: time.Minute,
        Overlap:     schedulerContract.OverlapSkip,
        Handler: func(ctx context.Context, in schedulerContract.Input) (string, error) {
            return "", articleSvc.PublishDue(ctx)
        },
    }}
}
```

要点：

- **必须在依赖注册与配置收集之后调用**：`RegisterJobs` 里通常要用 `app.Invoke` 取服务实例，框架在 `registerProviders`、`collectConfigs` 之后再收集任务（`SettingService` 等依赖 `*setting.Registry`）。
- `Key` 在子系统内唯一，只允许字母、数字、下划线、点和短横线；编码为 `builtin:<子系统>:<Key>`。
- `Cron` 支持 5 段（分 时 日 月 周）、6 段（秒 分 时 日 月 周）与 `@daily` 这类描述符。留空表示只能手动触发。
- `Handler` 返回的输出会原样写入执行记录；错误会记录为失败并按 `MaxAttempts` / `RetryBackoff` 自动重试。
- `ctx` 已按 `Timeout` 设置截止时间，处理函数应尽量响应 `ctx`。

### 内置任务的只读规则

代码是内置任务的唯一事实来源。每次启动都会按代码同步名称、Cron、时区、超时与重试策略：

- **不允许在管理端修改或删除**，只能启停、手动触发、查看执行记录。
- 管理员设置的启停状态会被保留；代码里移除的任务标记为「已下线」，不再排期；重新出现在代码里时恢复启用。
- 表达式或时区变化后，框架会按当前时间重新计算下次执行时间。

## 二、自定义任务

自定义任务由管理员在界面上创建，编码为 `custom:<雪花ID>`，支持三种执行方式：

| 执行方式 | 配置 |
| --- | --- |
| 调用子系统方法 | 选择子系统登记的动作，并按动作声明的参数填值 |
| HTTP 请求 | `{"method":"POST","url":"https://example.com/hook","headers":{"X-Token":"..."},"body":"{}","contentType":"application/json","successStatus":[200]}` |
| Shell 命令 | `{"command":"php think crontab","workingDir":"/srv/app"}` |

- 调用方法：脚本配置存为 `{"action":"action:<子系统>:<动作>","params":{...}}`，动作目录与参数表单由子系统声明（见下一节）。
- 执行时间由管理端的可视化弹窗生成表达式：按分钟 / 按小时 / 每天 / 每周 / 每月，或直接写自定义表达式；界面同时展示可读规则与接下来 5 次执行时间。
- HTTP 任务只允许 `http` / `https`；未配置 `successStatus` 时 2xx 视为成功。跨域重定向的每一跳都会重新校验主机白名单。
- Shell 任务在 Windows 用 `cmd /C`，其它系统用 `/bin/sh -c`；超时时结束整个进程组，避免留下后台子进程。
- 脚本配置可能包含 Token 等敏感值：列表接口不返回脚本，只有超管的任务详情接口返回。敏感值建议走环境变量或密钥管理，不要写死在脚本里。

## 三、注册可调用方法（动作）

当业务希望「由管理员把某个操作编排到任意时间点」，而不是由代码固定一个任务时，用动作：

```go
func (s *SubAppSwitch) RegisterActions() []scheduler.Action {
    return []scheduler.Action{{
        Key:         "power-on",
        Name:        "定时开机",
        Group:       "物理开关",
        Description: "对指定设备下发开机命令",
        Params: []scheduler.Param{
            {
                Name: "device", Label: "设备", Type: scheduler.ParamSelect, Required: true, Dynamic: true,
            },
        },
        // 动态候选：管理端选择动作后异步拉取，实现「先选设备再填其它参数」的联动。
        Options: func(ctx context.Context, params map[string]string) (map[string][]scheduler.ParamOption, error) {
            return map[string][]scheduler.ParamOption{
                "device": {{Value: "7", Label: "前台 1 号"}},
            }, nil
        },
        Handler: func(ctx context.Context, in scheduler.ActionInput) (string, error) {
            deviceID, err := in.Uint("device", 0)
            if err != nil {
                return "", err
            }
            return "", switchSvc.PowerOn(ctx, deviceID)
        },
    }}
}
```

要点：

- `SubApp` 实现 `contract/scheduler.ActionRegistrar` 的 `RegisterActions()`，与 `RegisterJobs` 一样在 `registerProviders`、`collectConfigs` 之后收集，方法里可以 `app.Invoke` 取服务。
- 动作编码为 `action:<子系统>:<Key>`；Key 只允许字母、数字、下划线、点和短横线。
- 参数类型支持 `string`、`text`、`int`、`bool`、`select`；`select` 用 `Options` 提供静态候选，或 `Dynamic: true` 由 `Action.Options` 运行时提供（`Multiple` 表示多选，值用逗号分隔）。
- `int` 可以用 `Min` / `Max` 限制范围；参数说明（`Description`、`Placeholder`）会展示在管理端表单里。
- 动作只声明「叫什么、有哪些参数、怎么执行」，**不带访问级别**：创建任务只对超管开放，手动触发走路由权限（需授权 + 按钮权限），登记了什么管理端就全量列出。
- 管理端保存任务时会按声明校验参数并补齐默认值，同时用候选 `label` 生成「开关：前台 1 号」这类可读摘要落库，列表不显示裸 ID。
- `Handler` 里的 `ctx` 已按任务超时设置 deadline；返回的输出写入执行记录，panic 会被捕获并记录堆栈。

### 已接入的示例

| 子系统 | 动作编码 | 参数 |
| --- | --- | --- |
| 通知中心（notify） | `action:notify:send-message` | 消息类型、标题、正文、跳转链接、接收人（动态多选）、渠道、消息类型编码、待办截止时间 |
| vlink 协调器（coordinator） | `action:coordinator:switch.send-command` | 开关（动态）、命令（动态，依赖开关） |

「执行开关命令」只允许选择开关里已经配置好的命令，角度与保持时间仍在开关命令中维护；这样定时任务不会绕开命令校验下发任意角度。命令候选依赖开关，管理端会先拉开关列表，选中后再拉该开关的命令。

## 四、执行模型（多实例安全）

不依赖 Redis，全部通过数据库条件更新抢占：

1. **排期**：扫描 `status=启用 AND next_run_at<=now` 的任务，用 `WHERE id=? AND next_run_at=?` 抢占该时点并写入新的 `next_run_at`，然后落一条待执行记录。
2. **去重**：待执行记录的 `dedupe_key`（任务编码 + 时点纳秒）有唯一索引，多实例重复排期只会成功一条。
3. **执行抢占**：`WHERE id=? AND status=待执行` 改成执行中，只有 `RowsAffected=1` 的实例真正执行。
4. **租约续期**：执行期间每 `lease-seconds/3` 续租；实例崩溃后，其它实例在租约到期时把记录收尾为失败。
5. **重试**：失败或超时且未达最大尝试次数时，按 `retry_backoff_seconds` 生成下一条待执行记录；达到上限后记录「已达最大尝试次数」。
6. **并发策略**：`跳过`（默认）时，已有待执行/执行中记录就写一条「已跳过」记录；`允许并发` 则照常排期。
7. **不补跑**：停机期间错过的时点不会集中补执行，恢复后从当前时间计算下一次，避免重启引发执行风暴。
8. **历史清理**：每天清理超过 `run-retention-days` 的终态记录。

## 五、表结构

任务表 `owl_scheduler_jobs`：

| 字段 | 说明 |
| --- | --- |
| `code` | 唯一编码：`builtin:<子系统>:<Key>` 或 `custom:<ID>` |
| `owner_app` / `job_key` | 所属子系统与子系统内标识（自定义任务为空） |
| `source` | 1 内置，2 自定义 |
| `cron` / `timezone` | 排期表达式与时区；Cron 为空表示仅手动 |
| `script_type` / `script_config` | 1 内置处理函数，2 HTTP，3 Shell，4 调用子系统方法；脚本配置 JSON |
| `action_code` / `action_name` / `script_summary` | 调用方法任务的动作快照与参数摘要，列表直接展示可读信息 |
| `timeout_seconds` / `max_attempts` / `retry_backoff_seconds` / `overlap_policy` | 执行与重试策略 |
| `status` | 1 启用，2 停用，3 已下线 |
| `next_run_at` | 下次计划执行时间；停用或已下线时为空 |
| `last_run_at` / `last_status` / `last_error` / `run_count` / `fail_count` | 统计快照 |

执行记录表 `owl_scheduler_runs`：

| 字段 | 说明 |
| --- | --- |
| `job_id` / `job_code` / `job_name` | 任务关联与快照（任务删除后历史仍可读） |
| `trigger_type` | 1 定时，2 手动，3 重试 |
| `status` | 1 待执行，2 执行中，3 成功，4 失败，5 已取消，6 超时，7 已跳过 |
| `planned_at` / `started_at` / `finished_at` / `duration_ms` | 时间线 |
| `attempt` / `max_attempts` / `retry_of_run_id` | 尝试次数与重试来源 |
| `payload` / `output` / `error_msg` / `stack` | 参数、输出、错误与 panic 堆栈 |
| `instance_id` / `lease_expires_at` | 执行归属与租约 |
| `dedupe_key` | 定时排期去重键（唯一索引，手动与重试为空） |

两台表都由框架自动迁移，子系统不需要登记。

## 六、配置

`scheduler.yaml` 由框架生成并按模板双向同步：

| 配置项 | 默认值 | 说明 |
| --- | --- | --- |
| `enabled` | `true` | 关闭后停止排期与执行，管理端仍可查看任务与历史 |
| `tick-seconds` | `10` | 扫描间隔 |
| `workers` | `4` | 单实例并发执行数 |
| `timezone` | `Asia/Shanghai` | 任务未指定时区时的默认值 |
| `run-retention-days` | `30` | 执行记录保留天数 |
| `max-output-bytes` | `65536` | 单条记录输出上限，超出截断 |
| `lease-seconds` | `60` | 执行租约时长 |
| `shell-enabled` | `true` | Shell 任务总开关 |
| `http-allowed-hosts` | `[]` | HTTP 任务主机白名单；空表示不限制 |

命令行模式（`ConsoleShell`）不会启动调度循环，避免执行完命令后残留后台协程。

## 七、管理端接口

| 方法 | 路径 | 权限 |
| --- | --- | --- |
| GET | `/api/v1/scheduler/jobs` | 需授权 |
| GET | `/api/v1/scheduler/jobs/:id` | 仅超管 |
| POST | `/api/v1/scheduler/jobs` | 仅超管 |
| PUT | `/api/v1/scheduler/jobs/:id` | 仅超管 |
| DELETE | `/api/v1/scheduler/jobs/:id` | 仅超管 |
| PUT | `/api/v1/scheduler/jobs/:id/status` | 需授权 |
| POST | `/api/v1/scheduler/jobs/:id/trigger` | 需授权 |
| GET | `/api/v1/scheduler/runs` | 需授权 |
| GET | `/api/v1/scheduler/runs/:id` | 需授权 |
| POST | `/api/v1/scheduler/runs/:id/retry` | 需授权 |
| POST | `/api/v1/scheduler/runs/:id/cancel` | 需授权 |
| POST | `/api/v1/scheduler/runs/cleanup` | 需授权 |
| POST | `/api/v1/scheduler/cron/preview` | 需授权 |
| GET | `/api/v1/scheduler/stats` | 需授权 |
| GET | `/api/v1/scheduler/actions` | 仅超管 |
| POST | `/api/v1/scheduler/actions/:code/options` | 仅超管 |

## 八、排查顺序

1. 管理端看不到任务：确认子系统实现了 `RegisterJobs`，且 `scheduler.yaml` 的 `enabled` 为 `true`、数据库可用。
2. 任务一直待执行：确认 `tick-seconds`、`workers` 配置与 `instance_id`/`lease_expires_at`；执行中记录卡住通常是实例崩溃，租约到期后会自动收尾。
3. 任务失败：看执行记录的 `error_msg` 与 `output`；内置任务 panic 会额外写入 `stack`。
4. 手动触发被拒：任务可能已停用或已下线，或上一次仍未结束（并发策略为跳过）；当前用户没有「手动触发定时任务」按钮权限时，路由会直接 403。
5. 动作下拉为空：确认子系统实现了 `RegisterActions`；动态候选返回空时，检查 `Action.Options` 的查询条件（例如命令依赖开关）。
6. Cron 没有按预期执行：用 `POST /scheduler/cron/preview` 确认时区与表达式，注意 6 段表达式第一段是秒。
