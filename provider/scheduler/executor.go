package scheduler

import (
	"context"
	"fmt"
	"runtime/debug"

	schedulerContract "bit-labs.cn/owl/contract/scheduler"
)

// runScript 按执行方式分派：内置任务调用子系统注册的处理函数，自定义任务走 HTTP / Shell。
//
// 返回的 stack 只在内置处理函数 panic 时非空，用于执行记录里定位问题。
func (m *Manager) runScript(ctx context.Context, job *Job, in schedulerContract.Input) (output string, err error, stack string) {
	switch schedulerContract.ScriptType(job.ScriptType) {
	case schedulerContract.ScriptTypeHandler:
		reg, ok := m.registry.Find(job.Code)
		if !ok || reg.Job.Handler == nil {
			return "", fmt.Errorf("任务处理函数未注册：请确认所属子系统 %s 已加载", job.OwnerApp), ""
		}
		return invokeHandler(ctx, reg.Job.Handler, in)

	case schedulerContract.ScriptTypeHTTP:
		output, err := m.execHTTP(ctx, job)
		return output, err, ""

	case schedulerContract.ScriptTypeShell:
		output, err := m.execShell(ctx, job)
		return output, err, ""

	default:
		if job.ScriptType == ScriptTypeAction {
			return m.execAction(ctx, job, in.RunID, in.Trigger)
		}
		return "", fmt.Errorf("不支持的执行方式：%s", ScriptTypeText(job.ScriptType)), ""
	}
}

// invokeHandler 调用内置处理函数并兜住 panic，保证一条任务的异常不会带走整个进程。
func invokeHandler(ctx context.Context, handler schedulerContract.Handler, in schedulerContract.Input) (output string, err error, stack string) {
	defer func() {
		if recovered := recover(); recovered != nil {
			output = ""
			err = fmt.Errorf("任务处理函数 panic: %v", recovered)
			stack = string(debug.Stack())
		}
	}()
	output, err = handler(ctx, in)
	return output, err, ""
}
