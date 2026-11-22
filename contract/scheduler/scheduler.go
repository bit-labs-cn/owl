// Package scheduler 定义子系统向框架登记定时任务所需的契约。
//
// 子系统在 SubApp 上实现 Registrar，即可把代码里写死的任务交给框架统一调度：
// 这些任务在管理端只读（可启停、可手动触发、可看执行记录），不允许改逻辑或删除。
package scheduler

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

// ScriptType 是任务的执行方式。
type ScriptType int8

const (
	// ScriptTypeHandler 由子系统在代码里提供的处理函数执行（内置任务）。
	ScriptTypeHandler ScriptType = 1
	// ScriptTypeHTTP 由框架发起一次 HTTP 请求执行（自定义任务）。
	ScriptTypeHTTP ScriptType = 2
	// ScriptTypeShell 由框架启动一个本地进程执行（自定义任务）。
	ScriptTypeShell ScriptType = 3
	// ScriptTypeAction 调用子系统登记的可调用方法（动作）。
	ScriptTypeAction ScriptType = 4
)

// String 返回便于日志与界面展示的名称。
func (t ScriptType) String() string {
	switch t {
	case ScriptTypeHandler:
		return "内置处理函数"
	case ScriptTypeHTTP:
		return "HTTP 请求"
	case ScriptTypeShell:
		return "Shell 命令"
	case ScriptTypeAction:
		return "调用子系统方法"
	default:
		return fmt.Sprintf("未知执行方式(%d)", int8(t))
	}
}

// OverlapPolicy 决定同一个任务在上一次还没跑完时，下一次到点该怎么处理。
type OverlapPolicy int8

const (
	// OverlapSkip 上一次仍在排队或执行中时，跳过本次并留下一条「已跳过」记录。
	OverlapSkip OverlapPolicy = 1
	// OverlapAllow 允许同一个任务并发执行。
	OverlapAllow OverlapPolicy = 2
)

// String 返回便于日志与界面展示的名称。
func (p OverlapPolicy) String() string {
	switch p {
	case OverlapSkip:
		return "跳过"
	case OverlapAllow:
		return "允许并发"
	default:
		return fmt.Sprintf("未知并发策略(%d)", int8(p))
	}
}

// TriggerType 说明这条执行记录是怎么来的。
type TriggerType int8

const (
	// TriggerCron 由 Cron 排期到点触发。
	TriggerCron TriggerType = 1
	// TriggerManual 由管理员在界面上手动触发。
	TriggerManual TriggerType = 2
	// TriggerRetry 由管理员对失败记录发起重试。
	TriggerRetry TriggerType = 3
)

// String 返回便于日志与界面展示的名称。
func (t TriggerType) String() string {
	switch t {
	case TriggerCron:
		return "定时"
	case TriggerManual:
		return "手动"
	case TriggerRetry:
		return "重试"
	default:
		return fmt.Sprintf("未知触发方式(%d)", int8(t))
	}
}

// Input 是传给内置任务处理函数的上下文信息。
type Input struct {
	// JobKey 是子系统内登记的任务标识（Job.Key）。
	JobKey string
	// RunID 是本次执行记录的 ID，便于把日志关联回执行记录。
	RunID uint
	// Trigger 说明本次执行是定时、手动还是重试。
	Trigger TriggerType
	// Payload 是手动触发时填写的 JSON 参数，定时触发时为空。
	Payload string
}

// Handler 是内置任务的执行体。返回的 output 会原样写入执行记录，便于排查。
//
// ctx 已按任务超时设置 deadline；任务被取消时 ctx 也会结束，处理函数应尽量响应 ctx。
type Handler func(ctx context.Context, in Input) (output string, err error)

// Job 是子系统登记的一个定时任务定义。
type Job struct {
	// Key 是子系统内唯一的任务标识，只允许字母、数字、下划线、点和短横线。
	Key string
	// Name 是给人看的任务名称。
	Name string
	// Description 说明任务做什么、依赖什么，会显示在管理端。
	Description string
	// Cron 是 5 段（分 时 日 月 周）或 6 段（秒 分 时 日 月 周）表达式，也支持 @daily 这类描述符。
	Cron string
	// Timezone 是排期使用的时区（如 Asia/Shanghai）；留空时用框架配置的默认时区。
	Timezone string
	// Timeout 是单次执行的超时时间；为 0 时用框架默认值。
	Timeout time.Duration
	// MaxAttempts 是包含首次执行在内的最大尝试次数；为 0 时按 1 次处理。
	MaxAttempts int
	// RetryBackoff 是失败后再次尝试的间隔；为 0 时用框架默认值。
	RetryBackoff time.Duration
	// Overlap 是并发策略；为 0 时按 OverlapSkip 处理。
	Overlap OverlapPolicy
	// Handler 是任务的执行体，内置任务必填。
	Handler Handler
}

// Registrar 是 SubApp 的可选能力：实现它即可登记本子系统的定时任务。
type Registrar interface {
	RegisterJobs() []Job
}

// Registration 是一条已经带上所属子系统的任务登记。
type Registration struct {
	AppName string
	Job     Job
}

// Code 返回内置任务在调度表里的唯一编码。
//
// 编码带上子系统名，避免不同子系统的同名 Key 互相覆盖；自定义任务使用 custom: 前缀。
func Code(appName, jobKey string) string {
	return "builtin:" + strings.TrimSpace(appName) + ":" + strings.TrimSpace(jobKey)
}

// Registry 收集本进程里所有子系统登记的任务与可调用方法。
//
// 与 setting.Registry 一样，它是启动期的一次性登记表：启动完成后只读。
type Registry struct {
	mu    sync.RWMutex
	items []Registration
	seen  map[string]struct{}

	actions *actionRegistry
}

// NewRegistry 返回一份空登记表。
func NewRegistry() *Registry {
	return &Registry{
		seen:    make(map[string]struct{}),
		actions: newActionRegistry(),
	}
}

// Add 登记一个子系统的任务。名称或 Key 为空、Key 重复时返回错误，启动阶段会直接暴露。
func (r *Registry) Add(appName string, jobs ...Job) error {
	appName = strings.TrimSpace(appName)
	if appName == "" {
		return fmt.Errorf("scheduler: 子系统名不能为空")
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	for _, job := range jobs {
		job.Key = strings.TrimSpace(job.Key)
		if job.Key == "" {
			return fmt.Errorf("scheduler: 子系统 %q 登记了没有 Key 的任务", appName)
		}
		if !validJobKey(job.Key) {
			return fmt.Errorf("scheduler: 子系统 %q 的任务 %q 只能包含字母、数字、下划线、点和短横线", appName, job.Key)
		}
		code := Code(appName, job.Key)
		if _, ok := r.seen[code]; ok {
			return fmt.Errorf("scheduler: 子系统 %q 重复登记任务 %q", appName, job.Key)
		}
		r.seen[code] = struct{}{}
		r.items = append(r.items, Registration{AppName: appName, Job: job})
	}
	return nil
}

// All 按登记顺序返回全部任务。返回值是副本，调用方可以安全修改。
func (r *Registry) All() []Registration {
	r.mu.RLock()
	defer r.mu.RUnlock()

	out := make([]Registration, len(r.items))
	copy(out, r.items)
	return out
}

// Find 按任务编码查找登记信息。
func (r *Registry) Find(code string) (Registration, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	for _, item := range r.items {
		if Code(item.AppName, item.Job.Key) == code {
			return item, true
		}
	}
	return Registration{}, false
}

// Keys 返回全部任务编码，按字典序排列，便于对比与测试。
func (r *Registry) Keys() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()

	keys := make([]string, 0, len(r.items))
	for _, item := range r.items {
		keys = append(keys, Code(item.AppName, item.Job.Key))
	}
	sort.Strings(keys)
	return keys
}

// AddActions 登记一个子系统的可调用方法。定义不合法或动作 Key 重复时返回错误。
func (r *Registry) AddActions(appName string, actions ...Action) error {
	if r.actions == nil {
		r.actions = newActionRegistry()
	}
	return r.actions.add(appName, actions...)
}

// Actions 按登记顺序返回全部可调用方法。
func (r *Registry) Actions() []ActionRegistration {
	if r.actions == nil {
		return nil
	}
	return r.actions.all()
}

// FindAction 按动作编码查找登记信息。
func (r *Registry) FindAction(code string) (ActionRegistration, bool) {
	if r.actions == nil {
		return ActionRegistration{}, false
	}
	return r.actions.find(code)
}

// ActionKeys 返回全部动作编码，按字典序排列，便于对比与测试。
func (r *Registry) ActionKeys() []string {
	if r.actions == nil {
		return nil
	}
	return r.actions.codes()
}

func validJobKey(key string) bool {
	for _, r := range key {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r == '_', r == '-', r == '.':
		default:
			return false
		}
	}
	return true
}
