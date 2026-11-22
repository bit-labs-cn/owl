package scheduler

import (
	"fmt"
	"time"

	schedulerContract "bit-labs.cn/owl/contract/scheduler"
)

// 任务来源：内置任务由子系统在代码里登记，自定义任务由管理员在界面上创建。
const (
	JobSourceBuiltin int8 = 1
	JobSourceCustom  int8 = 2
)

// ScriptTypeAction 是自定义任务的一种执行方式：调用子系统登记的可调用方法。
// 取值与 contract/scheduler 的 ScriptTypeAction 保持一致。
const ScriptTypeAction int8 = int8(schedulerContract.ScriptTypeAction)

// 任务状态。
const (
	// JobStatusEnabled 参与自动排期。
	JobStatusEnabled int8 = 1
	// JobStatusDisabled 不参与自动排期，管理员可以重新启用。
	JobStatusDisabled int8 = 2
	// JobStatusRetired 代码里已不再登记的内置任务，只能查看历史，不能再次排期。
	JobStatusRetired int8 = 3
)

// 执行记录状态。
const (
	RunStatusPending  int8 = 1
	RunStatusRunning  int8 = 2
	RunStatusSuccess  int8 = 3
	RunStatusFailed   int8 = 4
	RunStatusCanceled int8 = 5
	RunStatusTimeout  int8 = 6
	RunStatusSkipped  int8 = 7
)

// Job 是调度表里的一条任务定义。
//
// 内置任务的执行逻辑在子系统代码里，这里只保存排期与展示需要的快照；
// 自定义任务额外保存 HTTP / Shell 的脚本配置。
type Job struct {
	ID uint `gorm:"primarykey" json:"id,string"`

	// Code 是任务的全局唯一编码：内置任务是 builtin:<子系统>:<key>，自定义任务是 custom:<ID>。
	Code        string `gorm:"size:128;not null;uniqueIndex:uk_scheduler_job_code;comment:任务编码" json:"code"`
	Name        string `gorm:"size:128;not null;comment:任务名称" json:"name"`
	Description string `gorm:"size:512;not null;default:'';comment:任务说明" json:"description"`
	OwnerApp    string `gorm:"size:64;not null;default:'';comment:登记该任务的子系统" json:"ownerApp"`
	JobKey      string `gorm:"size:128;not null;default:'';comment:子系统内的任务标识" json:"jobKey"`
	Source      int8   `gorm:"not null;default:1;index:idx_scheduler_job_source;comment:1内置 2自定义" json:"source"`

	Cron     string `gorm:"size:64;not null;comment:Cron 表达式，为空表示只能手动触发" json:"cron"`
	Timezone string `gorm:"size:64;not null;default:'';comment:排期时区，空表示用框架默认时区" json:"timezone"`

	ScriptType   int8   `gorm:"not null;default:1;comment:1内置处理函数 2HTTP 请求 3Shell 命令 4调用子系统方法" json:"scriptType"`
	ScriptConfig string `gorm:"type:text;comment:脚本配置 JSON（仅任务详情返回）" json:"-"`
	// ActionCode / ActionName 是「调用子系统方法」任务的快照，列表直接展示可读名称，不解析脚本。
	ActionCode string `gorm:"size:160;not null;default:'';index:idx_scheduler_job_action;comment:调用的动作编码" json:"actionCode"`
	ActionName string `gorm:"size:128;not null;default:'';comment:调用的动作名称快照" json:"actionName"`
	// ScriptSummary 是参数的可读摘要，例如「开关：前台；命令：开机」。
	ScriptSummary string `gorm:"size:512;not null;default:'';comment:执行参数摘要" json:"scriptSummary"`

	TimeoutSeconds      int  `gorm:"not null;default:60;comment:单次执行超时秒数" json:"timeoutSeconds"`
	MaxAttempts         int  `gorm:"not null;default:1;comment:包含首次执行在内的最大尝试次数" json:"maxAttempts"`
	RetryBackoffSeconds int  `gorm:"not null;default:60;comment:失败后再次尝试的间隔秒数" json:"retryBackoffSeconds"`
	OverlapPolicy       int8 `gorm:"not null;default:1;comment:1跳过 2允许并发" json:"overlapPolicy"`

	Status    int8       `gorm:"not null;default:1;index:idx_scheduler_job_status;comment:1启用 2停用 3已下线" json:"status"`
	NextRunAt *time.Time `gorm:"index:idx_scheduler_job_next;comment:下次计划执行时间，为空表示不再自动排期" json:"nextRunAt,omitempty"`

	LastRunAt  *time.Time `gorm:"comment:最近一次执行时间" json:"lastRunAt,omitempty"`
	LastStatus *int8      `gorm:"comment:最近一次执行结果，空表示从未执行" json:"lastStatus,omitempty"`
	LastError  string     `gorm:"size:512;not null;default:'';comment:最近一次错误" json:"lastError"`
	RunCount   int64      `gorm:"not null;default:0;comment:累计执行次数" json:"runCount"`
	FailCount  int64      `gorm:"not null;default:0;comment:累计失败次数" json:"failCount"`

	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// TableName 固定表名，避免依赖各部署的命名策略。
func (Job) TableName() string { return "owl_scheduler_jobs" }

// IsBuiltin 报告任务是否由子系统在代码里登记。
func (j *Job) IsBuiltin() bool { return j.Source == JobSourceBuiltin }

// Run 是一次执行记录。
//
// 排期到点时先落一条待执行记录，再由任意一个实例抢占执行；因此多实例部署时
// 同一时点只会有一个实例真正执行。
type Run struct {
	ID uint `gorm:"primarykey" json:"id,string"`

	JobID   uint   `gorm:"not null;index:idx_scheduler_run_job;comment:任务ID" json:"jobId,string"`
	JobCode string `gorm:"size:128;not null;default:'';index:idx_scheduler_run_code;comment:任务编码快照" json:"jobCode"`
	JobName string `gorm:"size:128;not null;default:'';comment:任务名称快照" json:"jobName"`

	TriggerType int8       `gorm:"not null;default:1;comment:1定时 2手动 3重试" json:"triggerType"`
	Status      int8       `gorm:"not null;default:1;index:idx_scheduler_run_status,priority:1;comment:1待执行 2执行中 3成功 4失败 5已取消 6超时 7已跳过" json:"status"`
	Attempt     int        `gorm:"not null;default:0;comment:本次执行是第几次尝试，执行开始时写入" json:"attempt"`
	MaxAttempts int        `gorm:"not null;default:1;comment:本次执行允许的最大尝试次数快照" json:"maxAttempts"`
	PlannedAt   time.Time  `gorm:"not null;index:idx_scheduler_run_status,priority:2;comment:计划执行时间" json:"plannedAt"`
	StartedAt   *time.Time `gorm:"comment:开始执行时间" json:"startedAt,omitempty"`
	FinishedAt  *time.Time `gorm:"comment:执行结束时间" json:"finishedAt,omitempty"`
	DurationMs  int64      `gorm:"not null;default:0;comment:执行耗时毫秒" json:"durationMs"`

	RetryOfRunID uint `gorm:"not null;default:0;comment:重试来源执行记录ID" json:"retryOfRunId,string"`

	Payload  string `gorm:"type:text;comment:手动触发时填写的 JSON 参数" json:"payload"`
	Output   string `gorm:"type:text;comment:执行输出（超长会截断）" json:"output"`
	ErrorMsg string `gorm:"type:text;comment:错误信息" json:"errorMsg"`
	Stack    string `gorm:"type:text;comment:panic 堆栈" json:"stack"`

	InstanceID     string     `gorm:"size:64;not null;default:'';comment:执行该记录的实例标识" json:"instanceId"`
	LeaseExpiresAt *time.Time `gorm:"index:idx_scheduler_run_lease;comment:执行租约到期时间" json:"leaseExpiresAt,omitempty"`
	// DedupeKey 是定时排期的去重键；手动触发与重试为空，因此可以重复执行。
	DedupeKey *string `gorm:"size:160;uniqueIndex:uk_scheduler_run_dedupe;comment:定时排期去重键" json:"-"`

	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// TableName 固定表名，避免依赖各部署的命名策略。
func (Run) TableName() string { return "owl_scheduler_runs" }

// JobSourceText 返回任务来源的中文名称。
func JobSourceText(v int8) string {
	switch v {
	case JobSourceBuiltin:
		return "内置"
	case JobSourceCustom:
		return "自定义"
	default:
		return fmt.Sprintf("未知来源(%d)", v)
	}
}

// JobStatusText 返回任务状态的中文名称。
func JobStatusText(v int8) string {
	switch v {
	case JobStatusEnabled:
		return "启用"
	case JobStatusDisabled:
		return "停用"
	case JobStatusRetired:
		return "已下线"
	default:
		return fmt.Sprintf("未知状态(%d)", v)
	}
}

// RunStatusText 返回执行状态的中文名称。
func RunStatusText(v int8) string {
	switch v {
	case RunStatusPending:
		return "待执行"
	case RunStatusRunning:
		return "执行中"
	case RunStatusSuccess:
		return "成功"
	case RunStatusFailed:
		return "失败"
	case RunStatusCanceled:
		return "已取消"
	case RunStatusTimeout:
		return "超时"
	case RunStatusSkipped:
		return "已跳过"
	default:
		return fmt.Sprintf("未知状态(%d)", v)
	}
}

// TriggerTypeText 返回触发方式的中文名称。
func TriggerTypeText(v int8) string {
	switch schedulerContract.TriggerType(v) {
	case schedulerContract.TriggerCron:
		return "定时"
	case schedulerContract.TriggerManual:
		return "手动"
	case schedulerContract.TriggerRetry:
		return "重试"
	default:
		return fmt.Sprintf("未知触发方式(%d)", v)
	}
}

// ScriptTypeText 返回执行方式的中文名称。
func ScriptTypeText(v int8) string {
	switch schedulerContract.ScriptType(v) {
	case schedulerContract.ScriptTypeHandler:
		return "内置处理函数"
	case schedulerContract.ScriptTypeHTTP:
		return "HTTP 请求"
	case schedulerContract.ScriptTypeShell:
		return "Shell 命令"
	case schedulerContract.ScriptTypeAction:
		return "调用子系统方法"
	default:
		return fmt.Sprintf("未知执行方式(%d)", v)
	}
}

// TerminalRunStatuses 是可以被历史清理删除的终态。
func TerminalRunStatuses() []int8 {
	return []int8{RunStatusSuccess, RunStatusFailed, RunStatusCanceled, RunStatusTimeout, RunStatusSkipped}
}

// ActiveRunStatuses 表示任务仍有未完成的工作。
func ActiveRunStatuses() []int8 {
	return []int8{RunStatusPending, RunStatusRunning}
}

// CanRetry 报告这条执行记录是否允许手动重试。
func CanRetry(status int8) bool {
	return status == RunStatusFailed || status == RunStatusTimeout || status == RunStatusCanceled
}
