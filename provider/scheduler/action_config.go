package scheduler

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	schedulerContract "bit-labs.cn/owl/contract/scheduler"
)

// ActionConfig 是「调用子系统方法」任务的脚本配置。
type ActionConfig struct {
	Action string            `json:"action"`
	Params map[string]string `json:"params"`
}

// ParseActionConfig 读取动作任务配置。
func ParseActionConfig(raw string) (ActionConfig, error) {
	var cfg ActionConfig
	if strings.TrimSpace(raw) == "" {
		return cfg, errors.New("动作任务缺少配置")
	}
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return cfg, fmt.Errorf("动作任务配置无法解析: %w", err)
	}
	cfg.Action = strings.TrimSpace(cfg.Action)
	if cfg.Action == "" {
		return cfg, errors.New("动作任务缺少动作编码")
	}
	if cfg.Params == nil {
		cfg.Params = map[string]string{}
	}
	return cfg, nil
}

// BuildActionConfig 校验参数并生成可落库的配置与可读摘要。
//
// optionSets 用于动态候选：管理端保存前会先拉取一次候选，这里用它的 label 生成摘要，
// 避免列表里出现裸 ID。校验失败时返回可以直接展示给用户的错误。
func BuildActionConfig(actionCode string, action schedulerContract.Action, params map[string]string, optionSets map[string][]schedulerContract.ParamOption) (string, string, error) {
	actionCode = strings.TrimSpace(actionCode)
	if actionCode == "" {
		return "", "", errors.New("请选择要调用的方法")
	}
	normalized, err := normalizeActionParams(action, params)
	if err != nil {
		return "", "", err
	}
	raw, err := json.Marshal(ActionConfig{Action: actionCode, Params: normalized})
	if err != nil {
		return "", "", fmt.Errorf("序列化动作参数失败: %w", err)
	}
	return string(raw), summarizeActionParams(action, normalized, optionSets), nil
}

// normalizeActionParams 按 Param 声明校验取值、补齐默认值。
func normalizeActionParams(action schedulerContract.Action, params map[string]string) (map[string]string, error) {
	declared := make(map[string]schedulerContract.Param, len(action.Params))
	out := make(map[string]string, len(action.Params))

	for _, param := range action.Params {
		declared[param.Name] = param
		raw := strings.TrimSpace(params[param.Name])
		if raw == "" {
			raw = strings.TrimSpace(param.Default)
		}
		if raw == "" {
			if param.Required {
				return nil, fmt.Errorf("请填写%s", param.Label)
			}
			continue
		}

		switch param.Type {
		case schedulerContract.ParamString, schedulerContract.ParamText:
			// 文本没有额外约束
		case schedulerContract.ParamInt:
			value, err := strconv.Atoi(raw)
			if err != nil {
				return nil, fmt.Errorf("%s必须是整数", param.Label)
			}
			if param.Min != nil && value < *param.Min {
				return nil, fmt.Errorf("%s不能小于 %d", param.Label, *param.Min)
			}
			if param.Max != nil && value > *param.Max {
				return nil, fmt.Errorf("%s不能大于 %d", param.Label, *param.Max)
			}
		case schedulerContract.ParamBool:
			if _, err := strconv.ParseBool(raw); err != nil {
				return nil, fmt.Errorf("%s必须是布尔值", param.Label)
			}
		case schedulerContract.ParamSelect:
			values := splitParamValues(raw, param.Multiple)
			if len(values) == 0 {
				return nil, fmt.Errorf("请选择%s", param.Label)
			}
			if !param.Multiple && len(values) > 1 {
				return nil, fmt.Errorf("%s只能选择一个值", param.Label)
			}
			// 静态候选可以离线校验；动态候选只校验是否填写，由动作执行时再兜底。
			if !param.Dynamic {
				allowed := make(map[string]struct{}, len(param.Options))
				for _, option := range param.Options {
					allowed[option.Value] = struct{}{}
				}
				for _, value := range values {
					if _, ok := allowed[value]; !ok {
						return nil, fmt.Errorf("%s的取值 %q 不在候选范围内", param.Label, value)
					}
				}
			}
			raw = strings.Join(values, ",")
		default:
			return nil, fmt.Errorf("%s的类型不受支持", param.Label)
		}
		out[param.Name] = raw
	}

	// 拒绝未声明的参数，避免拼错参数名后被静默忽略。
	for name := range params {
		if _, ok := declared[name]; !ok {
			return nil, fmt.Errorf("动作没有声明参数 %q", name)
		}
	}
	return out, nil
}

func splitParamValues(raw string, multiple bool) []string {
	if !multiple {
		value := strings.TrimSpace(raw)
		if value == "" {
			return nil
		}
		return []string{value}
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if value := strings.TrimSpace(part); value != "" {
			out = append(out, value)
		}
	}
	return out
}

// summarizeActionParams 生成参数摘要。select 用候选的 label，避免列表里出现裸 ID。
func summarizeActionParams(action schedulerContract.Action, params map[string]string, optionSets map[string][]schedulerContract.ParamOption) string {
	parts := make([]string, 0, len(action.Params))
	for _, param := range action.Params {
		raw := strings.TrimSpace(params[param.Name])
		if raw == "" {
			continue
		}
		label := raw
		if param.Type == schedulerContract.ParamSelect {
			options := param.Options
			if param.Dynamic {
				if dynamic, ok := optionSets[param.Name]; ok {
					options = dynamic
				}
			}
			labels := make([]string, 0, 4)
			for _, value := range splitParamValues(raw, param.Multiple) {
				labels = append(labels, optionLabel(options, value))
			}
			label = strings.Join(labels, "、")
		}
		parts = append(parts, fmt.Sprintf("%s：%s", param.Label, label))
	}
	summary := strings.Join(parts, "；")
	if utf8.RuneCountInString(summary) > 240 {
		runes := []rune(summary)
		summary = string(runes[:240]) + "…"
	}
	return summary
}

func optionLabel(options []schedulerContract.ParamOption, value string) string {
	for _, option := range options {
		if option.Value == value {
			if strings.TrimSpace(option.Label) != "" {
				return option.Label
			}
			return option.Value
		}
	}
	return value
}

// ValidateActionConfig 校验已保存的动作配置是否仍可执行。
func ValidateActionConfig(registry *schedulerContract.Registry, raw string) (schedulerContract.ActionRegistration, map[string]string, error) {
	cfg, err := ParseActionConfig(raw)
	if err != nil {
		return schedulerContract.ActionRegistration{}, nil, err
	}
	reg, ok := registry.FindAction(cfg.Action)
	if !ok {
		return schedulerContract.ActionRegistration{}, nil, fmt.Errorf("动作 %s 未注册：请确认所属子系统已加载", cfg.Action)
	}
	normalized, err := normalizeActionParams(reg.Action, cfg.Params)
	if err != nil {
		return schedulerContract.ActionRegistration{}, nil, err
	}
	return reg, normalized, nil
}
