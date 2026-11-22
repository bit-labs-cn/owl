package scheduler

import (
	"strings"
	"time"
)

// 默认值在配置缺省时兜底，保证升级后新增配置项不会让调度停摆。
const (
	defaultTickSeconds      = 10
	defaultWorkers          = 4
	defaultTimezone         = "Asia/Shanghai"
	defaultRetentionDays    = 30
	defaultMaxOutputBytes   = 64 * 1024
	defaultLeaseSeconds     = 60
	defaultTaskTimeoutSecs  = 60
	defaultRetryBackoffSecs = 60
)

// Config 是 conf/scheduler.yaml 里 scheduler 节点的配置。
type Config struct {
	// Enabled 关闭后不再扫描排期与执行任务，管理端仍可查看内置任务与历史记录。
	Enabled bool `json:"enabled"`
	// TickSeconds 是扫描到点任务与待执行记录的间隔秒数。
	TickSeconds int `json:"tick-seconds"`
	// Workers 是单个实例同时执行的任务数上限。
	Workers int `json:"workers"`
	// Timezone 是任务未单独指定时区时使用的默认时区。
	Timezone string `json:"timezone"`
	// RunRetentionDays 是执行记录的保留天数，超过后自动清理终态记录。
	RunRetentionDays int `json:"run-retention-days"`
	// MaxOutputBytes 是单条执行记录保存的输出上限，超出部分截断。
	MaxOutputBytes int `json:"max-output-bytes"`
	// LeaseSeconds 是执行租约时长；实例崩溃后其它实例在该时间后接管收尾。
	LeaseSeconds int `json:"lease-seconds"`
	// ShellEnabled 是 Shell 任务的全局开关，关闭后所有 Shell 任务都不会执行。
	ShellEnabled bool `json:"shell-enabled"`
	// HTTPAllowedHosts 非空时，HTTP 任务只允许访问这些主机（支持 example.com 后缀匹配）。
	HTTPAllowedHosts []string `json:"http-allowed-hosts"`
}

// normalized 补齐缺省值并去掉非法数字，避免配置写错导致除零或空转。
func (c Config) normalized() Config {
	if c.TickSeconds <= 0 {
		c.TickSeconds = defaultTickSeconds
	}
	if c.Workers <= 0 {
		c.Workers = defaultWorkers
	}
	if c.RunRetentionDays <= 0 {
		c.RunRetentionDays = defaultRetentionDays
	}
	if c.MaxOutputBytes <= 0 {
		c.MaxOutputBytes = defaultMaxOutputBytes
	}
	if c.LeaseSeconds <= 0 {
		c.LeaseSeconds = defaultLeaseSeconds
	}
	c.Timezone = strings.TrimSpace(c.Timezone)
	if c.Timezone == "" {
		c.Timezone = defaultTimezone
	}

	hosts := make([]string, 0, len(c.HTTPAllowedHosts))
	for _, host := range c.HTTPAllowedHosts {
		host = strings.ToLower(strings.TrimSpace(host))
		if host != "" {
			hosts = append(hosts, host)
		}
	}
	c.HTTPAllowedHosts = hosts
	return c
}

func (c Config) tickInterval() time.Duration {
	return time.Duration(c.TickSeconds) * time.Second
}

func (c Config) leaseDuration() time.Duration {
	return time.Duration(c.LeaseSeconds) * time.Second
}
