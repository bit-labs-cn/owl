package scheduler

import (
	"errors"
	"fmt"
	"strings"
	"time"

	schedulerContract "bit-labs.cn/owl/contract/scheduler"
	"gorm.io/gorm"
)

// syncBuiltinJobs 把子系统登记的任务同步进调度表。
//
// 代码是内置任务的唯一事实来源：名称、Cron、时区、超时与重试策略都按代码刷新，
// 但保留管理员设置的启停状态；代码里已不再登记的任务标记为已下线，不再排期。
func (m *Manager) syncBuiltinJobs() error {
	if m.db == nil {
		return nil
	}

	registrations := m.registry.All()
	activeCodes := make([]string, 0, len(registrations))
	now := time.Now()

	for _, registration := range registrations {
		job := registration.Job
		code := schedulerContract.Code(registration.AppName, job.Key)
		activeCodes = append(activeCodes, code)

		if strings.TrimSpace(job.Cron) != "" {
			if err := ValidateCron(job.Cron, job.Timezone); err != nil {
				return fmt.Errorf("子系统 %s 的任务 %s 配置有误: %w", registration.AppName, job.Key, err)
			}
		}

		row := &Job{
			Code:                code,
			Name:                displayName(job),
			Description:         job.Description,
			OwnerApp:            registration.AppName,
			JobKey:              job.Key,
			Source:              JobSourceBuiltin,
			Cron:                strings.TrimSpace(job.Cron),
			Timezone:            strings.TrimSpace(job.Timezone),
			ScriptType:          int8(schedulerContract.ScriptTypeHandler),
			TimeoutSeconds:      timeoutSeconds(job.Timeout),
			MaxAttempts:         maxAttempts(job.MaxAttempts),
			RetryBackoffSeconds: backoffSeconds(job.RetryBackoff),
			OverlapPolicy:       int8(overlapPolicy(job.Overlap)),
			Status:              JobStatusEnabled,
		}
		next, err := m.NextRunFor(row.Cron, row.Timezone)
		if err != nil {
			return fmt.Errorf("子系统 %s 的任务 %s 计算下次执行时间失败: %w", registration.AppName, job.Key, err)
		}
		row.NextRunAt = next

		var existing Job
		err = m.db.Where("code = ?", code).First(&existing).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			if createErr := m.db.Create(row).Error; createErr != nil {
				return fmt.Errorf("登记内置任务 %s 失败: %w", code, createErr)
			}
			continue
		}
		if err != nil {
			return fmt.Errorf("读取内置任务 %s 失败: %w", code, err)
		}

		updates := map[string]any{
			"name":                  row.Name,
			"description":           row.Description,
			"owner_app":             row.OwnerApp,
			"job_key":               row.JobKey,
			"cron":                  row.Cron,
			"timezone":              row.Timezone,
			"script_type":           row.ScriptType,
			"script_config":         "",
			"script_summary":        "",
			"action_code":           "",
			"action_name":           "",
			"timeout_seconds":       row.TimeoutSeconds,
			"max_attempts":          row.MaxAttempts,
			"retry_backoff_seconds": row.RetryBackoffSeconds,
			"overlap_policy":        row.OverlapPolicy,
			"updated_at":            now,
		}
		// 已下线的任务重新出现在代码里时恢复排期；已停用的保持停用，尊重管理员的设置。
		if existing.Status == JobStatusRetired {
			updates["status"] = JobStatusEnabled
		}
		// Cron 或时区变化、或此前没有排期（例如表达式为空）时重新计算下次执行时间。
		if existing.Cron != row.Cron || existing.Timezone != row.Timezone || existing.NextRunAt == nil ||
			existing.Status == JobStatusRetired {
			updates["next_run_at"] = row.NextRunAt
		}
		if err := m.db.Model(&Job{}).Where("id = ?", existing.ID).Updates(updates).Error; err != nil {
			return fmt.Errorf("更新内置任务 %s 失败: %w", code, err)
		}
	}

	if err := m.retireMissingBuiltinJobs(activeCodes); err != nil {
		return err
	}
	return nil
}

// retireMissingBuiltinJobs 把代码里已不再登记的内置任务标记为已下线。
func (m *Manager) retireMissingBuiltinJobs(activeCodes []string) error {
	query := m.db.Model(&Job{}).Where("source = ?", JobSourceBuiltin)
	if len(activeCodes) > 0 {
		query = query.Where("code NOT IN ?", activeCodes)
	}
	return query.Updates(map[string]any{
		"status":      JobStatusRetired,
		"next_run_at": nil,
		"updated_at":  time.Now(),
	}).Error
}

// displayName 在任务没有写名称时用 Key 兜底，避免管理端出现空列。
func displayName(job schedulerContract.Job) string {
	if name := strings.TrimSpace(job.Name); name != "" {
		return name
	}
	return job.Key
}

func timeoutSeconds(d time.Duration) int {
	if d <= 0 {
		return defaultTaskTimeoutSecs
	}
	seconds := int(d / time.Second)
	if seconds <= 0 {
		return defaultTaskTimeoutSecs
	}
	return seconds
}

func maxAttempts(value int) int {
	if value <= 0 {
		return 1
	}
	return value
}

func backoffSeconds(d time.Duration) int {
	if d <= 0 {
		return defaultRetryBackoffSecs
	}
	seconds := int(d / time.Second)
	if seconds <= 0 {
		return defaultRetryBackoffSecs
	}
	return seconds
}

func overlapPolicy(value schedulerContract.OverlapPolicy) schedulerContract.OverlapPolicy {
	switch value {
	case schedulerContract.OverlapAllow:
		return schedulerContract.OverlapAllow
	default:
		return schedulerContract.OverlapSkip
	}
}
