package scheduler

import (
	"context"
	"errors"

	schedulerContract "bit-labs.cn/owl/contract/scheduler"
)

// Actions 返回本进程登记的全部可调用方法。管理端用它渲染动作目录与参数表单。
func (m *Manager) Actions() []schedulerContract.ActionRegistration {
	return m.registry.Actions()
}

// FindAction 按编码查找可调用方法。
func (m *Manager) FindAction(code string) (schedulerContract.ActionRegistration, bool) {
	return m.registry.FindAction(code)
}

// ActionOptions 拉取动作的动态参数候选。
//
// params 是表单当前已填写的参数，便于实现「先选开关、再列该开关的命令」这类联动。
func (m *Manager) ActionOptions(ctx context.Context, code string, params map[string]string) (map[string][]schedulerContract.ParamOption, error) {
	reg, ok := m.registry.FindAction(code)
	if !ok {
		return nil, errors.New("动作未注册：请确认所属子系统已加载")
	}
	if reg.Action.Options == nil {
		return map[string][]schedulerContract.ParamOption{}, nil
	}
	options, err := reg.Action.Options(ctx, params)
	if err != nil {
		return nil, err
	}
	if options == nil {
		options = map[string][]schedulerContract.ParamOption{}
	}
	return options, nil
}
