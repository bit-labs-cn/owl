package scheduler

import (
	"context"
	"strings"
	"testing"

	schedulerContract "bit-labs.cn/owl/contract/scheduler"
)

func testActionRegistry(t *testing.T) *schedulerContract.Registry {
	t.Helper()

	registry := schedulerContract.NewRegistry()
	if err := registry.AddActions("notify",
		schedulerContract.Action{
			Key:    "send",
			Name:   "发送通知",
			Group:  "通知中心",
			Params: []schedulerContract.Param{
				{Name: "title", Label: "标题", Type: schedulerContract.ParamString, Required: true},
				{Name: "kind", Label: "类型", Type: schedulerContract.ParamSelect, Default: "1", Options: []schedulerContract.ParamOption{
					{Value: "1", Label: "通知"},
					{Value: "2", Label: "待办"},
				}},
			},
			Handler: func(ctx context.Context, in schedulerContract.ActionInput) (string, error) {
				return "sent:" + in.Params["title"], nil
			},
		},
		schedulerContract.Action{
			Key:    "switch",
			Name:   "开关控制",
			Group:  "物理开关",
			Params: []schedulerContract.Param{
				{Name: "device", Label: "开关", Type: schedulerContract.ParamSelect, Required: true, Dynamic: true},
			},
			Options: func(ctx context.Context, params map[string]string) (map[string][]schedulerContract.ParamOption, error) {
				return map[string][]schedulerContract.ParamOption{
					"device": {{Value: "7", Label: "前台"}},
				}, nil
			},
			Handler: func(ctx context.Context, in schedulerContract.ActionInput) (string, error) {
				return "switched", nil
			},
		},
	); err != nil {
		t.Fatalf("登记动作失败: %v", err)
	}
	return registry
}

func TestRegistryRejectsInvalidAction(t *testing.T) {
	registry := schedulerContract.NewRegistry()

	if err := registry.AddActions("notify", schedulerContract.Action{
		Key:  "bad",
		Name: "坏的",
		Params: []schedulerContract.Param{
			{Name: "kind", Label: "类型", Type: schedulerContract.ParamSelect},
		},
		Handler: func(ctx context.Context, in schedulerContract.ActionInput) (string, error) { return "", nil },
	}); err == nil {
		t.Fatal("下拉参数没有候选也没有 Dynamic 时应报错")
	}

	if err := registry.AddActions("notify", schedulerContract.Action{
		Key:     "no-handler",
		Name:    "没有处理函数",
		Handler: nil,
	}); err == nil {
		t.Fatal("缺少处理函数时应报错")
	}

	action := schedulerContract.Action{
		Key:     "send",
		Name:    "发送",
		Handler: func(ctx context.Context, in schedulerContract.ActionInput) (string, error) { return "", nil },
	}
	if err := registry.AddActions("notify", action); err != nil {
		t.Fatalf("合法动作不应报错: %v", err)
	}
	if err := registry.AddActions("notify", action); err == nil {
		t.Fatal("重复登记同一动作应报错")
	}
}

func TestBuildActionConfigValidatesAndSummarizes(t *testing.T) {
	registry := testActionRegistry(t)
	reg, ok := registry.FindAction(schedulerContract.ActionCode("notify", "send"))
	if !ok {
		t.Fatal("动作应能按编码找到")
	}

	config, summary, err := BuildActionConfig(reg.Code, reg.Action, map[string]string{"title": "站会"}, nil)
	if err != nil {
		t.Fatalf("合法参数不应报错: %v", err)
	}
	if !strings.Contains(config, `"action":"action:notify:send"`) {
		t.Fatalf("配置应包含动作编码，实际 %s", config)
	}
	// 默认值应补齐，摘要使用可读 label。
	if !strings.Contains(config, `"kind":"1"`) {
		t.Fatalf("默认值应写入配置，实际 %s", config)
	}
	if !strings.Contains(summary, "类型：通知") {
		t.Fatalf("摘要应使用候选 label，实际 %q", summary)
	}

	if _, _, err := BuildActionConfig(reg.Code, reg.Action, map[string]string{}, nil); err == nil {
		t.Fatal("缺少必填参数应报错")
	}
	if _, _, err := BuildActionConfig(reg.Code, reg.Action, map[string]string{
		"title": "x", "kind": "9",
	}, nil); err == nil {
		t.Fatal("静态候选之外的取值应报错")
	}
	if _, _, err := BuildActionConfig(reg.Code, reg.Action, map[string]string{
		"title": "x", "unknown": "1",
	}, nil); err == nil {
		t.Fatal("未声明的参数应报错")
	}

	// 动态候选的 label 应参与摘要。
	reg, _ = registry.FindAction(schedulerContract.ActionCode("notify", "switch"))
	config, summary, err = BuildActionConfig(reg.Code, reg.Action, map[string]string{"device": "7"}, map[string][]schedulerContract.ParamOption{
		"device": {{Value: "7", Label: "前台"}},
	})
	if err != nil {
		t.Fatalf("动态参数不应报错: %v", err)
	}
	if !strings.Contains(config, `"device":"7"`) || !strings.Contains(summary, "开关：前台") {
		t.Fatalf("动态参数摘要不正确: config=%s summary=%q", config, summary)
	}
}

func TestExecActionRunsHandlerAndCapturesPanic(t *testing.T) {
	registry := testActionRegistry(t)
	m := newTestManager(t, nil, registry)

	job := &Job{
		ScriptType:   ScriptTypeAction,
		ScriptConfig: `{"action":"action:notify:send","params":{"title":"站会","kind":"1"}}`,
	}
	output, err, stack := m.runScript(context.Background(), job, schedulerContract.Input{RunID: 9, Trigger: schedulerContract.TriggerCron})
	if err != nil {
		t.Fatalf("动作应执行成功: %v", err)
	}
	if output != "sent:站会" || stack != "" {
		t.Fatalf("输出不正确: output=%q stack=%q", output, stack)
	}

	// 未注册的动作应直接失败。
	missing := &Job{ScriptType: ScriptTypeAction, ScriptConfig: `{"action":"action:notify:missing"}`}
	if _, err, _ := m.runScript(context.Background(), missing, schedulerContract.Input{}); err == nil {
		t.Fatal("未注册的动作应报错")
	}

	// handler panic 应被兜住并留下堆栈。
	panicRegistry := schedulerContract.NewRegistry()
	if err := panicRegistry.AddActions("x", schedulerContract.Action{
		Key:  "boom",
		Name: "会 panic",
		Handler: func(ctx context.Context, in schedulerContract.ActionInput) (string, error) {
			panic("kaboom")
		},
	}); err != nil {
		t.Fatalf("登记动作失败: %v", err)
	}
	pm := newTestManager(t, nil, panicRegistry)
	output, err, stack = pm.runScript(context.Background(), &Job{
		ScriptType:   ScriptTypeAction,
		ScriptConfig: `{"action":"action:x:boom"}`,
	}, schedulerContract.Input{})
	if err == nil || output != "" || stack == "" {
		t.Fatalf("panic 应被捕获: output=%q err=%v stack=%q", output, err, stack)
	}
}

func TestManagerActionOptions(t *testing.T) {
	registry := testActionRegistry(t)
	m := newTestManager(t, nil, registry)

	options, err := m.ActionOptions(context.Background(), schedulerContract.ActionCode("notify", "switch"), nil)
	if err != nil {
		t.Fatalf("拉取动态候选失败: %v", err)
	}
	if len(options["device"]) != 1 || options["device"][0].Label != "前台" {
		t.Fatalf("动态候选不正确: %+v", options)
	}
	if _, err := m.ActionOptions(context.Background(), "action:notify:missing", nil); err == nil {
		t.Fatal("未注册动作应报错")
	}
}
