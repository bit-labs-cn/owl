package scheduler

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"bit-labs.cn/owl/contract/log"
	schedulerContract "bit-labs.cn/owl/contract/scheduler"
	"bit-labs.cn/owl/provider/conf"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	// stackLimit 是 panic 堆栈的保存上限，避免一条异常撑爆执行记录。
	stackLimit = 16 * 1024
	// heartbeatFloor 是续租间隔的下限，避免租约配置过小时疯狂写库。
	heartbeatFloor = time.Second
	// cleanupInterval 是执行记录清理的检查间隔。
	cleanupInterval = 24 * time.Hour
	// shutdownWait 是停止时等待执行中任务收尾的最长时间。
	shutdownWait = 15 * time.Second
)

// runningRun 是本实例正在执行的一条记录，用于响应手动取消。
type runningRun struct {
	cancel   context.CancelFunc
	canceled atomic.Bool
}

// Manager 是定时任务引擎：同步内置任务、到点排期、抢占执行、失败重试与历史清理。
//
// 多实例部署时，排期与执行都通过数据库条件更新抢占，不依赖 Redis；
// 因此任意实例都可以接手，实例崩溃后由租约超时收尾。
type Manager struct {
	db         *gorm.DB
	registry   *schedulerContract.Registry
	logger     log.Logger
	cfg        Config
	instanceID string
	sem        chan struct{}

	ctx       context.Context
	cancel    context.CancelFunc
	wake      chan struct{}
	wg        sync.WaitGroup
	startOnce sync.Once

	running     sync.Map // runID -> *runningRun
	lastCleanup time.Time
}

// NewManager 从配置构造调度引擎。db 可以为空，此时只能查看任务，不能触发。
func NewManager(c *conf.Configure, logger log.Logger, registry *schedulerContract.Registry, db *gorm.DB) *Manager {
	cfg := Config{}
	if c != nil {
		if err := c.GetConfig("scheduler", &cfg); err != nil {
			panic(fmt.Errorf("读取 scheduler 配置失败: %w", err))
		}
	}
	return NewManagerWithConfig(db, registry, cfg, logger)
}

// NewManagerWithConfig 用显式配置构造调度引擎，便于嵌入方与测试直接指定参数。
func NewManagerWithConfig(db *gorm.DB, registry *schedulerContract.Registry, cfg Config, logger log.Logger) *Manager {
	cfg = cfg.normalized()
	if registry == nil {
		registry = schedulerContract.NewRegistry()
	}
	return &Manager{
		db:         db,
		registry:   registry,
		logger:     logger,
		cfg:        cfg,
		instanceID: newInstanceID(),
		sem:        make(chan struct{}, cfg.Workers),
		wake:       make(chan struct{}, 1),
	}
}

// newInstanceID 生成实例标识，用于租约归属判断与执行记录展示。
func newInstanceID() string {
	host, err := os.Hostname()
	if err != nil || strings.TrimSpace(host) == "" {
		host = "unknown-host"
	}
	return fmt.Sprintf("%s-%d-%d", host, os.Getpid(), time.Now().UnixNano())
}

// DB 返回调度引擎使用的数据库句柄。
func (m *Manager) DB() *gorm.DB { return m.db }

// Config 返回补齐默认值后的配置。
func (m *Manager) Config() Config { return m.cfg }

// InstanceID 返回当前实例标识。
func (m *Manager) InstanceID() string { return m.instanceID }

// Start 同步内置任务并启动扫描循环。重复调用只生效一次。
func (m *Manager) Start() {
	m.startOnce.Do(func() {
		m.ctx, m.cancel = context.WithCancel(context.Background())
		if m.db == nil {
			m.warn("定时任务引擎未启动：没有可用的数据库")
			return
		}
		if err := m.syncBuiltinJobs(); err != nil {
			panic(fmt.Errorf("同步内置定时任务失败: %w", err))
		}
		if !m.cfg.Enabled {
			m.info("定时任务调度已关闭（scheduler.enabled=false），仅保留管理端查看")
			return
		}
		m.wg.Add(1)
		go m.loop()
		m.info(fmt.Sprintf("定时任务调度已启动，实例 %s，并发 %d", m.instanceID, m.cfg.Workers))
	})
}

// Stop 停止扫描并等待执行中的任务收尾（最多 15 秒）。
func (m *Manager) Stop() {
	if m.cancel != nil {
		m.cancel()
	}
	done := make(chan struct{})
	go func() {
		m.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(shutdownWait):
		m.warn("停止定时任务时仍有任务未结束，已放弃等待")
	}
}

func (m *Manager) loop() {
	defer m.wg.Done()

	ticker := time.NewTicker(m.cfg.tickInterval())
	defer ticker.Stop()

	m.tick()
	for {
		select {
		case <-m.ctx.Done():
			return
		case <-ticker.C:
			m.tick()
		case <-m.wake:
			m.dispatchPendingRuns()
		}
	}
}

func (m *Manager) tick() {
	m.releaseExpiredLeases()
	m.enqueueDueJobs()
	m.dispatchPendingRuns()
	m.cleanupHistory()
}

// NextRunFor 计算任务的下一次执行时间。表达式为空时返回 nil，表示只能手动触发。
func (m *Manager) NextRunFor(cronExpr, tz string) (*time.Time, error) {
	if strings.TrimSpace(cronExpr) == "" {
		return nil, nil
	}
	next, ok, err := NextRun(cronExpr, tz, m.cfg.Timezone, time.Now())
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, nil
	}
	return &next, nil
}

// PreviewCron 返回接下来 count 次执行时间，供管理端在保存前预览。
func (m *Manager) PreviewCron(cronExpr, tz string, count int) ([]time.Time, error) {
	return PreviewRun(cronExpr, tz, m.cfg.Timezone, time.Now(), count)
}

// Trigger 手动触发一个任务，写入一条待执行记录并立即唤醒本实例的调度循环。
func (m *Manager) Trigger(ctx context.Context, code string, payload string) (*Run, error) {
	if m.db == nil {
		return nil, ErrDatabaseNotReady
	}
	if !m.cfg.Enabled {
		return nil, ErrSchedulerDisabled
	}

	var job Job
	err := m.db.WithContext(m.context(ctx)).Where("code = ?", code).First(&job).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrJobNotFound
	}
	if err != nil {
		return nil, err
	}
	if err := checkJobRunnable(&job); err != nil {
		return nil, err
	}
	if schedulerContract.OverlapPolicy(job.OverlapPolicy) == schedulerContract.OverlapSkip {
		active, countErr := m.hasActiveRun(&job)
		if countErr != nil {
			return nil, countErr
		}
		if active {
			return nil, ErrJobRunning
		}
	}

	run, err := m.createRun(runSpec{
		Job:       &job,
		PlannedAt: time.Now(),
		Trigger:   schedulerContract.TriggerManual,
		Payload:   strings.TrimSpace(payload),
		Status:    RunStatusPending,
	})
	if err != nil {
		return nil, err
	}
	m.wakeup()
	return run, nil
}

// Retry 对一条失败、超时或已取消的记录发起重试，生成一条新的执行记录。
func (m *Manager) Retry(ctx context.Context, runID uint) (*Run, error) {
	if m.db == nil {
		return nil, ErrDatabaseNotReady
	}
	if !m.cfg.Enabled {
		return nil, ErrSchedulerDisabled
	}

	var source Run
	err := m.db.WithContext(m.context(ctx)).Where("id = ?", runID).First(&source).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrRunNotFound
	}
	if err != nil {
		return nil, err
	}
	if !CanRetry(source.Status) {
		return nil, ErrRunNotRetryable
	}

	var job Job
	err = m.db.WithContext(m.context(ctx)).Where("id = ?", source.JobID).First(&job).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrJobNotFound
	}
	if err != nil {
		return nil, err
	}
	if err := checkJobRunnable(&job); err != nil {
		return nil, err
	}
	if schedulerContract.OverlapPolicy(job.OverlapPolicy) == schedulerContract.OverlapSkip {
		active, countErr := m.hasActiveRun(&job)
		if countErr != nil {
			return nil, countErr
		}
		if active {
			return nil, ErrJobRunning
		}
	}

	run, err := m.createRun(runSpec{
		Job:          &job,
		PlannedAt:    time.Now(),
		Trigger:      schedulerContract.TriggerRetry,
		Payload:      source.Payload,
		Status:       RunStatusPending,
		Attempt:      source.Attempt,
		RetryOfRunID: source.ID,
	})
	if err != nil {
		return nil, err
	}
	m.wakeup()
	return run, nil
}

// Cancel 取消一条执行记录。待执行的直接置为已取消；本实例执行中的会中断任务。
func (m *Manager) Cancel(ctx context.Context, runID uint) error {
	if m.db == nil {
		return ErrDatabaseNotReady
	}

	var run Run
	err := m.db.WithContext(m.context(ctx)).Where("id = ?", runID).First(&run).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ErrRunNotFound
	}
	if err != nil {
		return err
	}

	switch run.Status {
	case RunStatusPending:
		now := time.Now()
		res := m.db.Model(&Run{}).
			Where("id = ? AND status = ?", runID, RunStatusPending).
			Updates(map[string]any{
				"status":           RunStatusCanceled,
				"finished_at":      now,
				"error_msg":        "已由管理员取消",
				"lease_expires_at": nil,
			})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return ErrRunNotCancelable
		}
		return nil
	case RunStatusRunning:
		value, ok := m.running.Load(runID)
		if !ok {
			return ErrRunRunning
		}
		state := value.(*runningRun)
		state.canceled.Store(true)
		state.cancel()
		return nil
	default:
		return ErrRunNotCancelable
	}
}

// checkJobRunnable 判断任务当前是否允许触发。
func checkJobRunnable(job *Job) error {
	switch job.Status {
	case JobStatusEnabled:
		return nil
	case JobStatusDisabled:
		return ErrJobDisabled
	case JobStatusRetired:
		return ErrJobRetired
	default:
		return fmt.Errorf("任务状态异常(%d)", job.Status)
	}
}

// hasActiveRun 判断任务是否还有待执行或执行中的记录。
func (m *Manager) hasActiveRun(job *Job) (bool, error) {
	var count int64
	err := m.db.Model(&Run{}).
		Where("job_id = ? AND status IN ?", job.ID, ActiveRunStatuses()).
		Count(&count).Error
	return count > 0, err
}

// runSpec 是创建执行记录需要的参数。
type runSpec struct {
	Job          *Job
	PlannedAt    time.Time
	Trigger      schedulerContract.TriggerType
	Payload      string
	Status       int8
	Attempt      int
	RetryOfRunID uint
	DedupeKey    string
	Note         string
}

// createRun 写入一条执行记录。带排期去重键时，重复插入会被唯一索引挡掉并返回 nil。
func (m *Manager) createRun(spec runSpec) (*Run, error) {
	maxAttempts := spec.Job.MaxAttempts
	if maxAttempts <= 0 {
		maxAttempts = 1
	}
	run := &Run{
		JobID:        spec.Job.ID,
		JobCode:      spec.Job.Code,
		JobName:      spec.Job.Name,
		TriggerType:  int8(spec.Trigger),
		Status:       spec.Status,
		Attempt:      spec.Attempt,
		MaxAttempts:  maxAttempts,
		PlannedAt:    spec.PlannedAt,
		RetryOfRunID: spec.RetryOfRunID,
		Payload:      spec.Payload,
		Output:       spec.Note,
	}
	if spec.DedupeKey != "" {
		key := spec.DedupeKey
		run.DedupeKey = &key
	}
	if spec.Status == RunStatusSkipped {
		finished := spec.PlannedAt
		run.FinishedAt = &finished
	}

	err := m.db.Clauses(clause.OnConflict{DoNothing: true}).Create(run).Error
	if err != nil {
		return nil, err
	}
	if run.ID == 0 {
		// 唯一索引命中：另一个实例已经为同一时点排过队。
		return nil, nil
	}
	return run, nil
}

// enqueueDueJobs 找出到点的任务，抢占排期后写入待执行记录。
func (m *Manager) enqueueDueJobs() {
	now := time.Now()
	var jobs []Job
	err := m.db.
		Where("status = ? AND next_run_at IS NOT NULL AND next_run_at <= ?", JobStatusEnabled, now).
		Order("next_run_at asc").
		Limit(50).
		Find(&jobs).Error
	if err != nil {
		m.error("扫描到点定时任务失败: ", err)
		return
	}
	for i := range jobs {
		m.fireCron(&jobs[i], now)
	}
}

// fireCron 抢占一个到点时点的排期并发起执行。
func (m *Manager) fireCron(job *Job, now time.Time) {
	if job.NextRunAt == nil {
		return
	}
	due := *job.NextRunAt

	// 停机期间错过的时点不补跑：从当前时间重新计算，避免恢复瞬间执行风暴。
	base := due
	if now.After(base) {
		base = now
	}
	next, ok, err := NextRun(job.Cron, job.Timezone, m.cfg.Timezone, base)
	if err != nil || !ok {
		m.db.Model(&Job{}).Where("id = ?", job.ID).Updates(map[string]any{
			"status":      JobStatusDisabled,
			"next_run_at": nil,
			"last_error":  fmt.Sprintf("Cron 表达式无效，任务已停用: %v", err),
		})
		return
	}

	res := m.db.Model(&Job{}).
		Where("id = ? AND next_run_at = ?", job.ID, due).
		Updates(map[string]any{"next_run_at": next})
	if res.Error != nil {
		m.error("更新任务排期失败: ", res.Error)
		return
	}
	if res.RowsAffected == 0 {
		// 另一个实例已经抢到这个时点。
		return
	}

	if schedulerContract.OverlapPolicy(job.OverlapPolicy) == schedulerContract.OverlapSkip {
		active, countErr := m.hasActiveRun(job)
		if countErr != nil {
			m.error("检查任务是否仍在执行失败: ", countErr)
			return
		}
		if active {
			_, _ = m.createRun(runSpec{
				Job:       job,
				PlannedAt: due,
				Trigger:   schedulerContract.TriggerCron,
				Status:    RunStatusSkipped,
				DedupeKey: dedupeKey(job.Code, due),
				Note:      "上一次执行尚未结束，按并发策略跳过本次",
			})
			return
		}
	}

	if _, err := m.createRun(runSpec{
		Job:       job,
		PlannedAt: due,
		Trigger:   schedulerContract.TriggerCron,
		Status:    RunStatusPending,
		DedupeKey: dedupeKey(job.Code, due),
	}); err != nil {
		m.error("创建定时任务执行记录失败: ", err)
	}
}

// dedupeKey 生成定时排期的去重键。纳秒精度足以区分同一任务的不同时点。
func dedupeKey(code string, due time.Time) string {
	return fmt.Sprintf("%s@%d", code, due.UTC().UnixNano())
}

// dispatchPendingRuns 领取到点的待执行记录，交给本实例的工作协程执行。
func (m *Manager) dispatchPendingRuns() {
	var runs []Run
	err := m.db.
		Where("status = ? AND planned_at <= ?", RunStatusPending, time.Now()).
		Order("planned_at asc, id asc").
		Limit(m.cfg.Workers * 4).
		Find(&runs).Error
	if err != nil {
		m.error("扫描待执行定时任务失败: ", err)
		return
	}

	for i := range runs {
		select {
		case m.sem <- struct{}{}:
		default:
			return
		}
		runID := runs[i].ID
		m.wg.Add(1)
		go func() {
			defer m.wg.Done()
			defer func() { <-m.sem }()
			m.executeRun(runID)
		}()
	}
}

// claimRun 抢占一条待执行记录。只有把状态从待执行改成执行中的实例才真正执行。
func (m *Manager) claimRun(runID uint) bool {
	now := time.Now()
	res := m.db.Model(&Run{}).
		Where("id = ? AND status = ?", runID, RunStatusPending).
		Updates(map[string]any{
			"status":           RunStatusRunning,
			"started_at":       now,
			"finished_at":      nil,
			"instance_id":      m.instanceID,
			"lease_expires_at": now.Add(m.cfg.leaseDuration()),
			"attempt":          gorm.Expr("attempt + 1"),
		})
	if res.Error != nil {
		m.error("抢占定时任务执行记录失败: ", res.Error)
		return false
	}
	return res.RowsAffected == 1
}

// executeRun 执行一条已经被本实例抢占的记录，并把结果写回。
func (m *Manager) executeRun(runID uint) {
	if !m.claimRun(runID) {
		return
	}

	var run Run
	if err := m.db.Where("id = ?", runID).First(&run).Error; err != nil {
		m.error("读取定时任务执行记录失败: ", err)
		return
	}
	job := m.loadJob(run.JobID)
	if job == nil {
		m.finishRun(&run, RunStatusFailed, "", "任务已被删除，无法执行", "", time.Now())
		return
	}

	timeout := time.Duration(job.TimeoutSeconds) * time.Second
	if job.TimeoutSeconds <= 0 {
		timeout = defaultTaskTimeoutSecs * time.Second
	}
	jobCtx, cancel := context.WithTimeout(m.baseContext(), timeout)
	state := &runningRun{cancel: cancel}
	m.running.Store(run.ID, state)
	defer func() {
		cancel()
		m.running.Delete(run.ID)
	}()

	heartbeatCtx, stopHeartbeat := context.WithCancel(context.Background())
	defer stopHeartbeat()
	go m.heartbeat(heartbeatCtx, run.ID)

	output, execErr, stack := m.runScript(jobCtx, job, schedulerContract.Input{
		JobKey:  job.JobKey,
		RunID:   run.ID,
		Trigger: schedulerContract.TriggerType(run.TriggerType),
		Payload: run.Payload,
	})
	finished := time.Now()

	status, message := m.classifyFailure(jobCtx, state, execErr)
	m.finishRun(&run, status, output, message, stack, finished)

	m.afterRun(job, &run, status, message, finished)
}

// classifyFailure 把执行错误归类成超时、取消或失败。
func (m *Manager) classifyFailure(ctx context.Context, state *runningRun, err error) (int8, string) {
	if err == nil {
		return RunStatusSuccess, ""
	}
	if state != nil && state.canceled.Load() {
		return RunStatusCanceled, "已由管理员取消"
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return RunStatusTimeout, "执行超时：" + err.Error()
	}
	return RunStatusFailed, err.Error()
}

// finishRun 把执行结果写回执行记录。
func (m *Manager) finishRun(run *Run, status int8, output, message, stack string, finished time.Time) {
	started := run.StartedAt
	duration := int64(0)
	if started != nil {
		duration = finished.Sub(*started).Milliseconds()
	}
	updates := map[string]any{
		"status":           status,
		"finished_at":      finished,
		"duration_ms":      duration,
		"output":           truncateBytes(output, m.cfg.MaxOutputBytes),
		"error_msg":        truncateBytes(message, 4*1024),
		"stack":            truncateBytes(stack, stackLimit),
		"lease_expires_at": nil,
	}
	if err := m.db.Model(&Run{}).Where("id = ?", run.ID).Updates(updates).Error; err != nil {
		m.error("写回定时任务执行结果失败: ", err)
	}
}

// afterRun 更新任务的统计信息，并在允许时安排自动重试。
func (m *Manager) afterRun(job *Job, run *Run, status int8, message string, finished time.Time) {
	jobUpdates := map[string]any{
		"last_run_at": finished,
		"last_status": status,
		"last_error":  truncateBytes(message, 512),
		"run_count":   gorm.Expr("run_count + 1"),
	}
	if status == RunStatusFailed || status == RunStatusTimeout {
		jobUpdates["fail_count"] = gorm.Expr("fail_count + 1")
	}

	retryPlanned := false
	if (status == RunStatusFailed || status == RunStatusTimeout) && !m.stopping() {
		maxAttempts := run.MaxAttempts
		if maxAttempts <= 0 {
			maxAttempts = 1
		}
		if run.Attempt < maxAttempts {
			backoff := time.Duration(job.RetryBackoffSeconds) * time.Second
			if job.RetryBackoffSeconds <= 0 {
				backoff = defaultRetryBackoffSecs * time.Second
			}
			retryAt := finished.Add(backoff)
			if _, err := m.createRun(runSpec{
				Job:          job,
				PlannedAt:    retryAt,
				Trigger:      schedulerContract.TriggerRetry,
				Payload:      run.Payload,
				Status:       RunStatusPending,
				Attempt:      run.Attempt,
				RetryOfRunID: run.ID,
				Note:         fmt.Sprintf("第 %d 次尝试失败，%s 后自动重试", run.Attempt, backoff),
			}); err != nil {
				m.error("安排自动重试失败: ", err)
			} else {
				retryPlanned = true
			}
		}
	}
	if retryPlanned {
		jobUpdates["last_error"] = truncateBytes(message+"（已安排自动重试）", 512)
	} else if (status == RunStatusFailed || status == RunStatusTimeout) && run.Attempt >= run.MaxAttempts {
		jobUpdates["last_error"] = truncateBytes(message+"（已达最大尝试次数）", 512)
	}

	if err := m.db.Model(&Job{}).Where("id = ?", job.ID).Updates(jobUpdates).Error; err != nil {
		m.error("更新定时任务统计失败: ", err)
	}
	if retryPlanned {
		m.wakeup()
	}
}

// heartbeat 在执行期间续租，避免执行时间超过租约后被其它实例误判为失效。
func (m *Manager) heartbeat(ctx context.Context, runID uint) {
	interval := m.cfg.leaseDuration() / 3
	if interval < heartbeatFloor {
		interval = heartbeatFloor
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := m.db.Model(&Run{}).
				Where("id = ? AND status = ? AND instance_id = ?", runID, RunStatusRunning, m.instanceID).
				Update("lease_expires_at", time.Now().Add(m.cfg.leaseDuration())).Error; err != nil {
				m.error("续租定时任务执行记录失败: ", err)
			}
		}
	}
}

// releaseExpiredLeases 把租约到期仍未收尾的记录标记为失败，避免永久停在执行中。
func (m *Manager) releaseExpiredLeases() {
	now := time.Now()
	var expired []Run
	err := m.db.
		Where("status = ? AND lease_expires_at IS NOT NULL AND lease_expires_at < ?", RunStatusRunning, now).
		Limit(100).
		Find(&expired).Error
	if err != nil {
		m.error("扫描过期执行租约失败: ", err)
		return
	}

	for _, run := range expired {
		message := "执行实例停止响应，租约到期，执行结果未知"
		res := m.db.Model(&Run{}).
			Where("id = ? AND status = ?", run.ID, RunStatusRunning).
			Updates(map[string]any{
				"status":           RunStatusFailed,
				"finished_at":      now,
				"error_msg":        message,
				"lease_expires_at": nil,
			})
		if res.Error != nil {
			m.error("收尾过期执行记录失败: ", res.Error)
			continue
		}
		if res.RowsAffected == 0 {
			continue
		}
		m.db.Model(&Job{}).Where("id = ?", run.JobID).Updates(map[string]any{
			"last_run_at": now,
			"last_status": RunStatusFailed,
			"last_error":  message,
			"run_count":   gorm.Expr("run_count + 1"),
			"fail_count":  gorm.Expr("fail_count + 1"),
		})
	}
}

// cleanupHistory 每天清理一次超过保留天数的终态执行记录。
func (m *Manager) cleanupHistory() {
	if time.Since(m.lastCleanup) < cleanupInterval {
		return
	}
	m.lastCleanup = time.Now()

	cutoff := time.Now().AddDate(0, 0, -m.cfg.RunRetentionDays)
	res := m.db.
		Where("status IN ? AND finished_at IS NOT NULL AND finished_at < ?", TerminalRunStatuses(), cutoff).
		Delete(&Run{})
	if res.Error != nil {
		m.error("清理定时任务执行记录失败: ", res.Error)
		return
	}
	if res.RowsAffected > 0 {
		m.info(fmt.Sprintf("已清理 %d 条 %d 天前的定时任务执行记录", res.RowsAffected, m.cfg.RunRetentionDays))
	}
}

// loadJob 读取任务定义，不存在时返回 nil。
func (m *Manager) loadJob(id uint) *Job {
	job := new(Job)
	if err := m.db.Where("id = ?", id).First(job).Error; err != nil {
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			m.error("读取定时任务失败: ", err)
		}
		return nil
	}
	return job
}

// wakeup 唤醒扫描循环尽快处理刚写入的记录。
func (m *Manager) wakeup() {
	select {
	case m.wake <- struct{}{}:
	default:
	}
}

func (m *Manager) baseContext() context.Context {
	if m.ctx != nil {
		return m.ctx
	}
	return context.Background()
}

// stopping 报告引擎是否正在停止；停止期间失败的任务不再安排自动重试。
func (m *Manager) stopping() bool {
	return m.ctx != nil && m.ctx.Err() != nil
}

func (m *Manager) context(ctx context.Context) context.Context {
	if ctx != nil {
		return ctx
	}
	return context.Background()
}

func (m *Manager) info(args ...any) {
	if m.logger != nil {
		m.logger.Info(args...)
	}
}

func (m *Manager) warn(args ...any) {
	if m.logger != nil {
		m.logger.Warning(args...)
	}
}

func (m *Manager) error(args ...any) {
	if m.logger != nil {
		m.logger.Error(args...)
	}
}

// truncateBytes 按字节上限截断，且不切断多字节字符。
func truncateBytes(text string, limit int) string {
	if limit <= 0 || len(text) <= limit {
		return text
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return text[:cut] + fmt.Sprintf("\n[内容超过 %d 字节，已截断]", limit)
}
