package scheduler

import (
	"testing"
	"time"
)

func TestParseCronSupportsFiveAndSixFields(t *testing.T) {
	expressions := []string{
		"*/5 * * * *",
		"*/10 * * * * *",
		"@daily",
	}
	for _, expr := range expressions {
		if _, err := ParseCron(expr); err != nil {
			t.Fatalf("表达式 %q 应该能解析: %v", expr, err)
		}
	}

	if _, err := ParseCron("not-a-cron"); err == nil {
		t.Fatal("非法表达式应该报错")
	}
	if err := ValidateCron("", ""); err == nil {
		t.Fatal("空表达式应该报错")
	}
}

func TestNextRunAndPreview(t *testing.T) {
	base := time.Date(2026, 1, 1, 10, 0, 30, 0, time.UTC)

	next, ok, err := NextRun("*/5 * * * *", "", "UTC", base)
	if err != nil {
		t.Fatalf("计算下次执行时间失败: %v", err)
	}
	if !ok {
		t.Fatal("有表达式的任务应该能算出下次执行时间")
	}
	want := time.Date(2026, 1, 1, 10, 5, 0, 0, time.UTC)
	if !next.Equal(want) {
		t.Fatalf("下次执行时间应为 %s，实际 %s", want, next)
	}

	if _, ok, err := NextRun("", "", "UTC", base); err != nil || ok {
		t.Fatal("空表达式应返回 ok=false 且不报错")
	}

	preview, err := PreviewRun("0 * * * *", "", "UTC", base, 3)
	if err != nil {
		t.Fatalf("预览失败: %v", err)
	}
	if len(preview) != 3 {
		t.Fatalf("应返回 3 个时间，实际 %d", len(preview))
	}
	if !preview[0].Equal(time.Date(2026, 1, 1, 11, 0, 0, 0, time.UTC)) {
		t.Fatalf("第一个预览时间不对: %s", preview[0])
	}
}

func TestParseTimezoneFallsBack(t *testing.T) {
	loc := ParseTimezone("Asia/Shanghai", "")
	if loc == nil {
		t.Fatal("时区解析不应返回 nil")
	}
	if _, offset := time.Now().In(loc).Zone(); offset != 8*3600 {
		t.Fatalf("Asia/Shanghai 偏移应为 8 小时，实际 %d", offset)
	}

	// 非法时区退回本地时区，不应该让任务因为时区配置写错而无法执行。
	if ParseTimezone("Not/AZone", "") == nil {
		t.Fatal("非法时区应回退而不是返回 nil")
	}
}
