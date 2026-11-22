package scheduler

import "errors"

// 调度引擎对外暴露的业务错误。管理端 service 会把它们翻译成带错误码的业务错误。
var (
	ErrDatabaseNotReady  = errors.New("数据库未就绪，无法操作定时任务")
	ErrSchedulerDisabled = errors.New("定时任务引擎未启用，无法手动触发")

	ErrJobNotFound = errors.New("定时任务不存在")
	ErrJobDisabled = errors.New("定时任务已停用，请先启用")
	ErrJobRetired  = errors.New("定时任务已下线，不能再执行")
	ErrJobRunning  = errors.New("定时任务仍在执行，本次触发已跳过")

	ErrRunNotFound      = errors.New("执行记录不存在")
	ErrRunNotRetryable  = errors.New("该执行记录不能重试")
	ErrRunNotCancelable = errors.New("该执行记录不能取消")
	ErrRunRunning       = errors.New("执行记录正在其它实例上运行，无法取消")
)
