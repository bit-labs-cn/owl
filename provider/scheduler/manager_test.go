package scheduler

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	schedulerContract "bit-labs.cn/owl/contract/scheduler"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func testConfig() Config {
	return Config{
		Enabled:          true,
		TickSeconds:      1,
		Workers:          2,
		Timezone:         "UTC",
		RunRetentionDays: 30,
		MaxOutputBytes:   4096,
		LeaseSeconds:     30,
		ShellEnabled:     true,
	}.normalized()
}

func newTestDB(t *testing.T) *gorm.DB {
	t.Helper()

	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "scheduler-test.db")), &gorm.Config{
		Logger:                                   logger.Default.LogMode(logger.Silent),
		DisableForeignKeyConstraintWhenMigrating: true,
	})
	if err != nil {
		t.Fatalf("打开测试数据库失败: %v", err)
	}
	if err := db.AutoMigrate(&Job{}, &Run{}); err != nil {
		t.Fatalf("迁移测试表失败: %v", err)
	}
	// Windows 上文件句柄不关掉会阻止 TempDir 清理，测试结束先关闭连接池。
	if sqlDB, err := db.DB(); err == nil {
		t.Cleanup(func() { _ = sqlDB.Close() })
	}
	return db
}

func newTestManager(t *testing.T, db *gorm.DB, registry *schedulerContract.Registry) *Manager {
	t.Helper()

	cfg := testConfig()
	if registry == nil {
		registry = schedulerContract.NewRegistry()
	}
	return &Manager{
		db:         db,
		registry:   registry,
		cfg:        cfg,
		instanceID: "test-" + t.Name(),
		sem:        make(chan struct{}, cfg.Workers),
		wake:       make(chan struct{}, 1),
	}
}

func mustRegistry(t *testing.T, appName string, jobs ...schedulerContract.Job) *schedulerContract.Registry {
	t.Helper()

	registry := schedulerContract.NewRegistry()
	if err := registry.Add(appName, jobs...); err != nil {
		t.Fatalf("登记任务失败: %v", err)
	}
	return registry
}

func findJob(t *testing.T, db *gorm.DB, code string) *Job {
	t.Helper()

	job := new(Job)
	if err := db.Where("code = ?", code).First(job).Error; err != nil {
		t.Fatalf("读取任务 %s 失败: %v", code, err)
	}
	return job
}

func TestSyncBuiltinJobsKeepsStatusAndRetiresMissing(t *testing.T) {
	db := newTestDB(t)
	cronJob := schedulerContract.Job{Key: "publish", Name: "发布到点文章", Cron: "*/5 * * * *"}
	manualJob := schedulerContract.Job{Key: "manual", Name: "手动回填"}

	m := newTestManager(t, db, mustRegistry(t, "cms", cronJob, manualJob))
	if err := m.syncBuiltinJobs(); err != nil {
		t.Fatalf("同步内置任务失败: %v", err)
	}

	publish := findJob(t, db, schedulerContract.Code("cms", "publish"))
	if publish.Status != JobStatusEnabled {
		t.Fatalf("新登记任务应为启用，实际 %d", publish.Status)
	}
	if publish.NextRunAt == nil {
		t.Fatal("有 Cron 的任务应算好下次执行时间")
	}
	if publish.Source != JobSourceBuiltin || publish.OwnerApp != "cms" || publish.JobKey != "publish" {
		t.Fatalf("内置任务字段不正确: %+v", publish)
	}

	manual := findJob(t, db, schedulerContract.Code("cms", "manual"))
	if manual.NextRunAt != nil {
		t.Fatal("没有 Cron 的任务不应有下次执行时间")
	}

	// 管理员停用后再次同步，不应被代码覆盖回启用。
	if err := db.Model(&Job{}).Where("id = ?", publish.ID).Update("status", JobStatusDisabled).Error; err != nil {
		t.Fatalf("停用任务失败: %v", err)
	}
	if err := m.syncBuiltinJobs(); err != nil {
		t.Fatalf("再次同步失败: %v", err)
	}
	if got := findJob(t, db, publish.Code).Status; got != JobStatusDisabled {
		t.Fatalf("同步不应覆盖管理员设置的停用状态，实际 %d", got)
	}

	// 代码里移除的任务应标记为已下线，不再排期。
	m2 := newTestManager(t, db, mustRegistry(t, "cms", cronJob))
	if err := m2.syncBuiltinJobs(); err != nil {
		t.Fatalf("同步（移除任务）失败: %v", err)
	}
	retired := findJob(t, db, manual.Code)
	if retired.Status != JobStatusRetired {
		t.Fatalf("代码里移除的任务应下下线，实际 %d", retired.Status)
	}
	if retired.NextRunAt != nil {
		t.Fatal("已下线任务不应保留下次执行时间")
	}

	// 任务重新出现在代码里时恢复排期。
	m3 := newTestManager(t, db, mustRegistry(t, "cms", cronJob, manualJob))
	if err := m3.syncBuiltinJobs(); err != nil {
		t.Fatalf("同步（恢复任务）失败: %v", err)
	}
	if got := findJob(t, db, manual.Code).Status; got != JobStatusEnabled {
		t.Fatalf("重新登记的任务应恢复启用，实际 %d", got)
	}
}

func TestSyncRejectsInvalidBuiltinCron(t *testing.T) {
	db := newTestDB(t)
	m := newTestManager(t, db, mustRegistry(t, "cms", schedulerContract.Job{
		Key:  "broken",
		Name: "坏的表达式",
		Cron: "99 99 * * *",
	}))
	if err := m.syncBuiltinJobs(); err == nil {
		t.Fatal("非法内置 Cron 应在启动期直接报错")
	}
}

func TestClaimRunIsExclusive(t *testing.T) {
	db := newTestDB(t)
	m := newTestManager(t, db, nil)

	job := &Job{Code: "custom:1", Name: "抢占测试", Source: JobSourceCustom, Status: JobStatusEnabled, Cron: "*/5 * * * *"}
	if err := db.Create(job).Error; err != nil {
		t.Fatalf("创建任务失败: %v", err)
	}
	run := &Run{JobID: job.ID, JobCode: job.Code, JobName: job.Name, TriggerType: int8(schedulerContract.TriggerManual), Status: RunStatusPending, PlannedAt: time.Now()}
	if err := db.Create(run).Error; err != nil {
		t.Fatalf("创建执行记录失败: %v", err)
	}

	other := newTestManager(t, db, nil)
	if !m.claimRun(run.ID) {
		t.Fatal("第一个实例应能抢到执行记录")
	}
	if other.claimRun(run.ID) {
		t.Fatal("执行记录已被抢占，第二个实例不应再抢到")
	}

	reloaded := new(Run)
	if err := db.Where("id = ?", run.ID).First(reloaded).Error; err != nil {
		t.Fatalf("读取执行记录失败: %v", err)
	}
	if reloaded.Status != RunStatusRunning {
		t.Fatalf("抢占后状态应为执行中，实际 %d", reloaded.Status)
	}
	if reloaded.Attempt != 1 {
		t.Fatalf("首次抢占应把尝试次数置为 1，实际 %d", reloaded.Attempt)
	}
	if reloaded.InstanceID != m.instanceID {
		t.Fatalf("执行记录应归属抢占实例，实际 %s", reloaded.InstanceID)
	}
}

func TestExecuteHandlerSuccessAndFailureRetry(t *testing.T) {
	db := newTestDB(t)

	okJob := schedulerContract.Job{
		Key:  "ok",
		Name: "成功的任务",
		Cron: "*/5 * * * *",
		Handler: func(ctx context.Context, in schedulerContract.Input) (string, error) {
			return "处理完成", nil
		},
	}
	badJob := schedulerContract.Job{
		Key:          "bad",
		Name:         "失败的任务",
		Cron:         "*/5 * * * *",
		MaxAttempts:  2,
		RetryBackoff: time.Second,
		Handler: func(ctx context.Context, in schedulerContract.Input) (string, error) {
			return "", errors.New("依赖服务不可用")
		},
	}
	m := newTestManager(t, db, mustRegistry(t, "cms", okJob, badJob))
	if err := m.syncBuiltinJobs(); err != nil {
		t.Fatalf("同步任务失败: %v", err)
	}

	okRow := findJob(t, db, schedulerContract.Code("cms", "ok"))
	okRun := &Run{JobID: okRow.ID, JobCode: okRow.Code, JobName: okRow.Name, TriggerType: int8(schedulerContract.TriggerCron), Status: RunStatusPending, PlannedAt: time.Now(), MaxAttempts: 1}
	if err := db.Create(okRun).Error; err != nil {
		t.Fatalf("创建成功任务执行记录失败: %v", err)
	}
	m.executeRun(okRun.ID)

	reloaded := new(Run)
	if err := db.Where("id = ?", okRun.ID).First(reloaded).Error; err != nil {
		t.Fatalf("读取执行记录失败: %v", err)
	}
	if reloaded.Status != RunStatusSuccess {
		t.Fatalf("任务应执行成功，实际状态 %d，错误 %s", reloaded.Status, reloaded.ErrorMsg)
	}
	if !strings.Contains(reloaded.Output, "处理完成") {
		t.Fatalf("执行输出应写入记录，实际 %q", reloaded.Output)
	}
	if got := findJob(t, db, okRow.Code); got.RunCount != 1 || got.LastStatus == nil || *got.LastStatus != RunStatusSuccess {
		t.Fatalf("任务统计未更新: runCount=%d lastStatus=%v", got.RunCount, got.LastStatus)
	}

	badRow := findJob(t, db, schedulerContract.Code("cms", "bad"))
	badRun := &Run{JobID: badRow.ID, JobCode: badRow.Code, JobName: badRow.Name, TriggerType: int8(schedulerContract.TriggerCron), Status: RunStatusPending, PlannedAt: time.Now(), MaxAttempts: 2}
	if err := db.Create(badRun).Error; err != nil {
		t.Fatalf("创建失败任务执行记录失败: %v", err)
	}
	m.executeRun(badRun.ID)

	failed := new(Run)
	if err := db.Where("id = ?", badRun.ID).First(failed).Error; err != nil {
		t.Fatalf("读取失败记录失败: %v", err)
	}
	if failed.Status != RunStatusFailed {
		t.Fatalf("任务应执行失败，实际状态 %d", failed.Status)
	}
	if !strings.Contains(failed.ErrorMsg, "依赖服务不可用") {
		t.Fatalf("失败原因应写入记录，实际 %q", failed.ErrorMsg)
	}

	var retryRuns []Run
	if err := db.Where("job_id = ? AND status = ?", badRow.ID, RunStatusPending).Find(&retryRuns).Error; err != nil {
		t.Fatalf("读取自动重试记录失败: %v", err)
	}
	if len(retryRuns) != 1 {
		t.Fatalf("首次失败后应安排一条自动重试，实际 %d 条", len(retryRuns))
	}
	if retryRuns[0].TriggerType != int8(schedulerContract.TriggerRetry) || retryRuns[0].RetryOfRunID != badRun.ID {
		t.Fatalf("自动重试记录字段不正确: %+v", retryRuns[0])
	}
	if retryRuns[0].Attempt != 1 {
		t.Fatalf("自动重试应继承上一次尝试次数，实际 %d", retryRuns[0].Attempt)
	}

	// 第二次也失败：达到上限后不再安排重试。
	m.executeRun(retryRuns[0].ID)
	if got := findJob(t, db, badRow.Code); !strings.Contains(got.LastError, "已达最大尝试次数") {
		t.Fatalf("达到上限后应记录提示，实际 %q", got.LastError)
	}
	var pending int64
	if err := db.Model(&Run{}).Where("job_id = ? AND status = ?", badRow.ID, RunStatusPending).Count(&pending).Error; err != nil {
		t.Fatalf("统计待执行记录失败: %v", err)
	}
	if pending != 0 {
		t.Fatalf("达到最大尝试次数后不应再安排重试，实际 %d 条", pending)
	}
}

func TestTriggerRulesAndCancel(t *testing.T) {
	db := newTestDB(t)
	registry := mustRegistry(t, "cms", schedulerContract.Job{
		Key:  "manual",
		Name: "手动任务",
		Handler: func(ctx context.Context, in schedulerContract.Input) (string, error) {
			return "", nil
		},
	})
	m := newTestManager(t, db, registry)
	if err := m.syncBuiltinJobs(); err != nil {
		t.Fatalf("同步任务失败: %v", err)
	}
	code := schedulerContract.Code("cms", "manual")

	disabled := findJob(t, db, code)
	if err := db.Model(&Job{}).Where("id = ?", disabled.ID).Update("status", JobStatusDisabled).Error; err != nil {
		t.Fatalf("停用任务失败: %v", err)
	}
	if _, err := m.Trigger(context.Background(), code, ""); !errors.Is(err, ErrJobDisabled) {
		t.Fatalf("停用任务应拒绝触发，实际 %v", err)
	}

	if err := db.Model(&Job{}).Where("id = ?", disabled.ID).Updates(map[string]any{"status": JobStatusEnabled, "overlap_policy": int8(schedulerContract.OverlapSkip)}).Error; err != nil {
		t.Fatalf("启用任务失败: %v", err)
	}
	first, err := m.Trigger(context.Background(), code, "")
	if err != nil {
		t.Fatalf("启用后应能手动触发: %v", err)
	}
	if first.Status != RunStatusPending || first.TriggerType != int8(schedulerContract.TriggerManual) {
		t.Fatalf("手动触发的执行记录不正确: %+v", first)
	}

	// 并发策略为跳过时，已有待执行记录就不能再触发。
	if _, err := m.Trigger(context.Background(), code, ""); !errors.Is(err, ErrJobRunning) {
		t.Fatalf("已有待执行记录时应拒绝重复触发，实际 %v", err)
	}

	if err := m.Cancel(context.Background(), first.ID); err != nil {
		t.Fatalf("取消待执行记录失败: %v", err)
	}
	canceled := new(Run)
	if err := db.Where("id = ?", first.ID).First(canceled).Error; err != nil {
		t.Fatalf("读取记录失败: %v", err)
	}
	if canceled.Status != RunStatusCanceled {
		t.Fatalf("取消后状态应为已取消，实际 %d", canceled.Status)
	}
	if err := m.Cancel(context.Background(), first.ID); !errors.Is(err, ErrRunNotCancelable) {
		t.Fatalf("已完成的记录不应再次取消，实际 %v", err)
	}
}

func TestCreateRunDedupeAndExpiredLease(t *testing.T) {
	db := newTestDB(t)
	m := newTestManager(t, db, nil)

	job := &Job{Code: "custom:2", Name: "去重测试", Source: JobSourceCustom, Status: JobStatusEnabled}
	if err := db.Create(job).Error; err != nil {
		t.Fatalf("创建任务失败: %v", err)
	}
	due := time.Now().Truncate(time.Second)
	spec := runSpec{
		Job:       job,
		PlannedAt: due,
		Trigger:   schedulerContract.TriggerCron,
		Status:    RunStatusPending,
		DedupeKey: dedupeKey(job.Code, due),
	}
	first, err := m.createRun(spec)
	if err != nil || first == nil {
		t.Fatalf("首次排期应成功: run=%v err=%v", first, err)
	}
	second, err := m.createRun(spec)
	if err != nil {
		t.Fatalf("重复排期不应报错: %v", err)
	}
	if second != nil {
		t.Fatal("同一时点重复排期应被去重键挡掉")
	}

	// 租约到期后应把执行中记录收尾为失败，避免永久卡在执行中。
	past := time.Now().Add(-time.Minute)
	stuck := &Run{JobID: job.ID, JobCode: job.Code, JobName: job.Name, TriggerType: int8(schedulerContract.TriggerCron), Status: RunStatusRunning, PlannedAt: due, LeaseExpiresAt: &past}
	if err := db.Create(stuck).Error; err != nil {
		t.Fatalf("创建卡住的执行记录失败: %v", err)
	}
	m.releaseExpiredLeases()

	reloaded := new(Run)
	if err := db.Where("id = ?", stuck.ID).First(reloaded).Error; err != nil {
		t.Fatalf("读取记录失败: %v", err)
	}
	if reloaded.Status != RunStatusFailed {
		t.Fatalf("租约到期应标记为失败，实际 %d", reloaded.Status)
	}
	if reloaded.LeaseExpiresAt != nil {
		t.Fatal("收尾后应清空租约时间")
	}
}
