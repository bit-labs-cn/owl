package scheduler

import (
	"errors"
	"fmt"
	"strings"
	"time"
	// 内嵌时区数据库：部署机上没有 zoneinfo 时，Asia/Shanghai 这类时区也能正常解析。
	_ "time/tzdata"

	"github.com/robfig/cron/v3"
)

var (
	// fiveFieldParser 支持标准 5 段表达式（分 时 日 月 周）与 @daily 这类描述符。
	fiveFieldParser = cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow | cron.Descriptor)
	// sixFieldParser 支持 6 段表达式（秒 分 时 日 月 周）。
	sixFieldParser = cron.NewParser(cron.Second | cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow | cron.Descriptor)
)

// ParseCron 解析 Cron 表达式。表达式为空时返回错误，调用方应把空表达式当成「仅手动触发」。
func ParseCron(expr string) (cron.Schedule, error) {
	expr = strings.TrimSpace(expr)
	if expr == "" {
		return nil, errors.New("Cron 表达式不能为空")
	}

	parser := fiveFieldParser
	if !strings.HasPrefix(expr, "@") && len(strings.Fields(expr)) == 6 {
		parser = sixFieldParser
	}
	schedule, err := parser.Parse(expr)
	if err != nil {
		return nil, fmt.Errorf("Cron 表达式无效: %w", err)
	}
	return schedule, nil
}

// ParseTimezone 解析时区；为空时用 fallback，两者都不可用时退回本地时区。
func ParseTimezone(tz, fallback string) *time.Location {
	tz = strings.TrimSpace(tz)
	if tz == "" {
		tz = strings.TrimSpace(fallback)
	}
	if tz == "" {
		return time.Local
	}
	loc, err := time.LoadLocation(tz)
	if err != nil {
		return time.Local
	}
	return loc
}

// ValidateCron 校验表达式与时区，返回可直接展示给用户的错误。
func ValidateCron(expr, tz string) error {
	expr = strings.TrimSpace(expr)
	if expr == "" {
		return errors.New("请填写 Cron 表达式")
	}
	if _, err := ParseCron(expr); err != nil {
		return err
	}
	tz = strings.TrimSpace(tz)
	if tz == "" {
		return nil
	}
	if _, err := time.LoadLocation(tz); err != nil {
		return fmt.Errorf("时区无效: %s", tz)
	}
	return nil
}

// NextRun 计算 after 之后的下一次执行时间。表达式为空时返回 false，表示只能手动触发。
func NextRun(expr, tz, defaultTZ string, after time.Time) (time.Time, bool, error) {
	expr = strings.TrimSpace(expr)
	if expr == "" {
		return time.Time{}, false, nil
	}
	schedule, err := ParseCron(expr)
	if err != nil {
		return time.Time{}, false, err
	}
	loc := ParseTimezone(tz, defaultTZ)
	return schedule.Next(after.In(loc)), true, nil
}

// PreviewRun 返回从 after 开始的下 count 次执行时间，供管理端预览。
func PreviewRun(expr, tz, defaultTZ string, after time.Time, count int) ([]time.Time, error) {
	if count <= 0 {
		count = 5
	}
	if count > 20 {
		count = 20
	}
	schedule, err := ParseCron(expr)
	if err != nil {
		return nil, err
	}
	loc := ParseTimezone(tz, defaultTZ)
	cursor := after.In(loc)
	out := make([]time.Time, 0, count)
	for i := 0; i < count; i++ {
		cursor = schedule.Next(cursor)
		out = append(out, cursor)
	}
	return out, nil
}
