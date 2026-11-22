package scheduler

import (
	"context"
	"fmt"
	"runtime/debug"

	schedulerContract "bit-labs.cn/owl/contract/scheduler"
)

// execAction 执行「调用子系统方法」任务。
func (m *Manager) execAction(ctx context.Context, job *Job, runID uint, trigger schedulerContract.TriggerType) (output string, err error, stack string) {
	reg, params, err := ValidateActionConfig(m.registry, job.ScriptConfig)
	if err != nil {
		return "", err, ""
	}
	if reg.Action.Handler == nil {
		return "", fmt.Errorf("动作 %s 没有可执行的处理函数", reg.Code), ""
	}
	return invokeAction(ctx, reg.Action.Handler, schedulerContract.ActionInput{
		ActionKey: reg.Action.Key,
		RunID:     runID,
		Trigger:   trigger,
		Params:    params,
	})
}

// invokeAction 调用可调用方法并兜住 panic，避免一条任务的异常带走整个进程。
func invokeAction(ctx context.Context, handler schedulerContract.ActionHandler, in schedulerContract.ActionInput) (output string, err error, stack string) {
	defer func() {
		if recovered := recover(); recovered != nil {
			output = ""
			err = fmt.Errorf("动作执行 panic: %v", recovered)
			stack = string(debug.Stack())
		}
	}()
	output, err = handler(ctx, in)
	return output, err, ""
}
