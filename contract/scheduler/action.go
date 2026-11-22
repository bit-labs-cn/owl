package scheduler

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// ParamType 是动作参数的输入类型。
type ParamType string

const (
	// ParamString 单行文本。
	ParamString ParamType = "string"
	// ParamText 多行文本。
	ParamText ParamType = "text"
	// ParamInt 整数。
	ParamInt ParamType = "int"
	// ParamBool 布尔，取值为 true / false。
	ParamBool ParamType = "bool"
	// ParamSelect 从候选值中选择；Multiple 为 true 时是多选。
	ParamSelect ParamType = "select"
)

// ParamOption 是下拉候选。
type ParamOption struct {
	Value    string `json:"value"`
	Label    string `json:"label"`
	Disabled bool   `json:"disabled,omitempty"`
}

// Param 描述一个动作参数。管理端据此渲染表单，保存与执行时据此校验。
type Param struct {
	// Name 是参数键，只允许字母、数字与下划线，调用方按它取值。
	Name string `json:"name"`
	// Label 是给人看的参数名称。
	Label string `json:"label"`
	// Type 是输入类型。
	Type ParamType `json:"type"`
	// Required 表示必填。
	Required bool `json:"required"`
	// Default 是默认值，留空表示没有默认值。
	Default string `json:"default"`
	// Placeholder 是输入框占位提示。
	Placeholder string `json:"placeholder"`
	// Description 说明参数含义、取值范围或注意事项。
	Description string `json:"description"`
	// Multiple 仅对 select 生效：多选时值用逗号分隔。
	Multiple bool `json:"multiple"`
	// Options 是静态候选；Dynamic 为 true 时由 Action.Options 运行时提供。
	Options []ParamOption `json:"options,omitempty"`
	// Dynamic 表示候选来自运行时，管理端选择动作后异步拉取。
	Dynamic bool `json:"dynamic,omitempty"`
	// Min / Max 用于整数范围校验。
	Min *int `json:"min,omitempty"`
	Max *int `json:"max,omitempty"`
}

// ActionInput 是动作处理函数的入参。
type ActionInput struct {
	// ActionKey 是子系统内登记的动作标识（Action.Key）。
	ActionKey string
	// RunID 是本次执行记录 ID，可用于业务侧幂等键。
	RunID uint
	// Trigger 说明本次执行是定时、手动还是重试。
	Trigger TriggerType
	// Params 是已经按 Param 校验并填好默认值的字符串参数。
	Params map[string]string
}

// String 读取文本参数，未填时返回默认值。
func (in ActionInput) String(name, def string) string {
	if value := strings.TrimSpace(in.Params[name]); value != "" {
		return value
	}
	return def
}

// Int 读取整数参数，未填时返回默认值。
func (in ActionInput) Int(name string, def int) (int, error) {
	raw := strings.TrimSpace(in.Params[name])
	if raw == "" {
		return def, nil
	}
	value, err := strconv.Atoi(raw)
	if err != nil {
		return 0, fmt.Errorf("参数 %s 必须是整数", name)
	}
	return value, nil
}

// Bool 读取布尔参数，未填时返回默认值。
func (in ActionInput) Bool(name string, def bool) (bool, error) {
	raw := strings.TrimSpace(in.Params[name])
	if raw == "" {
		return def, nil
	}
	value, err := strconv.ParseBool(raw)
	if err != nil {
		return false, fmt.Errorf("参数 %s 必须是布尔值", name)
	}
	return value, nil
}

// Uint 读取无符号整数参数，未填时返回默认值。
func (in ActionInput) Uint(name string, def uint) (uint, error) {
	value, err := in.Int(name, int(def))
	if err != nil {
		return 0, err
	}
	if value < 0 {
		return 0, fmt.Errorf("参数 %s 不能为负数", name)
	}
	return uint(value), nil
}

// Uints 读取多选或逗号分隔的无符号整数参数。
func (in ActionInput) Uints(name string) ([]uint, error) {
	out := make([]uint, 0)
	for _, part := range in.Split(name) {
		value, err := strconv.ParseUint(part, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("参数 %s 包含非数字取值", name)
		}
		out = append(out, uint(value))
	}
	return out, nil
}

// Split 读取多选参数，按逗号拆分成去空后的字符串。
func (in ActionInput) Split(name string) []string {
	raw := strings.TrimSpace(in.Params[name])
	if raw == "" {
		return nil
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

// ActionHandler 是可调用方法的执行体。
type ActionHandler func(ctx context.Context, in ActionInput) (output string, err error)

// ActionOptions 为 Dynamic 参数提供运行时候选。
//
// params 是表单当前已填写的参数，便于实现「先选开关、再列该开关的命令」这类联动。
type ActionOptions func(ctx context.Context, params map[string]string) (map[string][]ParamOption, error)

// Action 是子系统登记的一个可调用方法。
//
// 与 Job 的区别：Job 是已经绑好时间点的完整任务；Action 是可被管理员编排到自定义任务里的动作，
// 参数由子系统声明，管理端据此生成表单并做校验。
//
// 动作只声明「叫什么、有哪些参数、怎么执行」，不声明谁能用：
// 创建 / 修改任务只对超管开放，手动触发走路由权限（需授权 + 按钮权限），动作本身不再做角色判断。
type Action struct {
	// Key 是子系统内唯一的动作标识，只允许字母、数字与短横线、下划线、点。
	Key string
	// Name 是给人看的动作名称。
	Name string
	// Description 说明动作做什么、影响范围与风险。
	Description string
	// Group 是管理端分组名称，例如「物理开关」「通知中心」。
	Group string
	// Params 是动作参数声明。
	Params []Param
	// Handler 是动作执行体。
	Handler ActionHandler
	// Options 可选：为 Dynamic 参数提供候选。
	Options ActionOptions
}

// ActionRegistration 是带上所属子系统的动作登记。
type ActionRegistration struct {
	AppName string
	Action  Action
	Code    string
}

// ActionCode 返回动作的全局唯一编码。
func ActionCode(appName, actionKey string) string {
	return "action:" + strings.TrimSpace(appName) + ":" + strings.TrimSpace(actionKey)
}

// ActionRegistrar 是 SubApp 的可选能力：实现它即可登记本子系统的可调用方法。
type ActionRegistrar interface {
	RegisterActions() []Action
}

// actionRegistry 保存各子系统的动作定义。
type actionRegistry struct {
	mu    sync.RWMutex
	items []ActionRegistration
	seen  map[string]struct{}
}

func newActionRegistry() *actionRegistry {
	return &actionRegistry{seen: make(map[string]struct{})}
}

// Add 登记一个子系统的动作，定义不合法或重复时返回错误。
func (r *actionRegistry) add(appName string, actions ...Action) error {
	appName = strings.TrimSpace(appName)
	if appName == "" {
		return fmt.Errorf("scheduler: 登记动作时子系统名不能为空")
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	for _, action := range actions {
		action.Key = strings.TrimSpace(action.Key)
		if action.Key == "" {
			return fmt.Errorf("scheduler: 子系统 %q 登记了没有 Key 的动作", appName)
		}
		if !validActionKey(action.Key) {
			return fmt.Errorf("scheduler: 子系统 %q 的动作 %q 只能包含字母、数字、下划线、点和短横线", appName, action.Key)
		}
		code := ActionCode(appName, action.Key)
		if _, ok := r.seen[code]; ok {
			return fmt.Errorf("scheduler: 子系统 %q 重复登记动作 %q", appName, action.Key)
		}
		if err := validateActionDefinition(action); err != nil {
			return fmt.Errorf("scheduler: 子系统 %q 的动作 %q: %w", appName, action.Key, err)
		}
		r.seen[code] = struct{}{}
		r.items = append(r.items, ActionRegistration{AppName: appName, Action: action, Code: code})
	}
	return nil
}

// all 按登记顺序返回全部动作。
func (r *actionRegistry) all() []ActionRegistration {
	r.mu.RLock()
	defer r.mu.RUnlock()

	out := make([]ActionRegistration, len(r.items))
	copy(out, r.items)
	return out
}

// find 按动作编码查找。
func (r *actionRegistry) find(code string) (ActionRegistration, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	for _, item := range r.items {
		if item.Code == code {
			return item, true
		}
	}
	return ActionRegistration{}, false
}

// codes 返回全部动作编码，按字典序排列。
func (r *actionRegistry) codes() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()

	out := make([]string, 0, len(r.items))
	for _, item := range r.items {
		out = append(out, item.Code)
	}
	sort.Strings(out)
	return out
}

// validateActionDefinition 检查动作声明是否自洽。
func validateActionDefinition(action Action) error {
	if strings.TrimSpace(action.Name) == "" {
		return fmt.Errorf("动作名称不能为空")
	}
	if action.Handler == nil {
		return fmt.Errorf("动作缺少处理函数")
	}

	seen := make(map[string]struct{}, len(action.Params))
	for _, param := range action.Params {
		name := strings.TrimSpace(param.Name)
		if name == "" {
			return fmt.Errorf("存在没有 Name 的参数")
		}
		if !validActionKey(name) {
			return fmt.Errorf("参数 %q 只能包含字母、数字、下划线、点和短横线", name)
		}
		if _, ok := seen[name]; ok {
			return fmt.Errorf("参数 %q 重复", name)
		}
		seen[name] = struct{}{}
		if strings.TrimSpace(param.Label) == "" {
			return fmt.Errorf("参数 %q 缺少 Label", name)
		}
		switch param.Type {
		case ParamString, ParamText, ParamInt, ParamBool:
		case ParamSelect:
			if !param.Dynamic && len(param.Options) == 0 {
				return fmt.Errorf("参数 %q 是下拉选择，需要提供 Options 或标记 Dynamic", name)
			}
		default:
			return fmt.Errorf("参数 %q 的类型 %q 不受支持", name, param.Type)
		}
		if param.Min != nil && param.Max != nil && *param.Min > *param.Max {
			return fmt.Errorf("参数 %q 的最小值不能大于最大值", name)
		}
	}
	return nil
}

func validActionKey(key string) bool {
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
