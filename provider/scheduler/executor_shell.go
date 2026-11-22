package scheduler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

// ShellJobConfig 是自定义 Shell 任务的脚本配置。
type ShellJobConfig struct {
	Command    string `json:"command"`
	WorkingDir string `json:"workingDir"`
}

func parseShellConfig(raw string) (ShellJobConfig, error) {
	var cfg ShellJobConfig
	if strings.TrimSpace(raw) == "" {
		return cfg, errors.New("Shell 任务缺少脚本配置")
	}
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return cfg, fmt.Errorf("Shell 任务配置无法解析: %w", err)
	}
	cfg.Command = strings.TrimSpace(cfg.Command)
	cfg.WorkingDir = strings.TrimSpace(cfg.WorkingDir)
	if cfg.Command == "" {
		return cfg, errors.New("请填写要执行的命令")
	}
	return cfg, nil
}

// ValidateShellConfig 供管理端保存前校验脚本配置。
func ValidateShellConfig(raw string) error {
	cfg, err := parseShellConfig(raw)
	if err != nil {
		return err
	}
	if cfg.WorkingDir != "" {
		info, statErr := os.Stat(cfg.WorkingDir)
		if statErr != nil {
			return fmt.Errorf("工作目录不可用: %w", statErr)
		}
		if !info.IsDir() {
			return errors.New("工作目录必须是目录")
		}
	}
	return nil
}

// execShell 启动一个本地进程执行命令，输出合并 stdout 与 stderr。
func (m *Manager) execShell(ctx context.Context, job *Job) (string, error) {
	if !m.cfg.ShellEnabled {
		return "", errors.New("Shell 任务已在配置中关闭（scheduler.shell-enabled=false）")
	}
	cfg, err := parseShellConfig(job.ScriptConfig)
	if err != nil {
		return "", err
	}
	if cfg.WorkingDir != "" {
		info, statErr := os.Stat(cfg.WorkingDir)
		if statErr != nil {
			return "", fmt.Errorf("工作目录不可用: %w", statErr)
		}
		if !info.IsDir() {
			return "", errors.New("工作目录必须是目录")
		}
	}

	cmd := newShellCommand(ctx, cfg.Command)
	cmd.Dir = cfg.WorkingDir
	prepareProcess(cmd)
	// 超时时连同子进程一起结束，避免 sh -c 退出后留下后台子进程。
	cmd.Cancel = func() error { return killProcessTree(cmd) }
	cmd.WaitDelay = 5 * time.Second

	out := newLimitedBuffer(m.cfg.MaxOutputBytes)
	cmd.Stdout = out
	cmd.Stderr = out

	if err := cmd.Start(); err != nil {
		return "", fmt.Errorf("启动命令失败: %w", err)
	}
	waitErr := cmd.Wait()

	output := out.String()
	if out.Truncated() {
		output += fmt.Sprintf("\n[输出超过 %d 字节，已截断]", m.cfg.MaxOutputBytes)
	}

	// ctx 结束优先于进程退出码：超时和取消要分别记录，不能只看 exit code。
	if ctxErr := ctx.Err(); ctxErr != nil {
		return output, ctxErr
	}
	if waitErr != nil {
		var exitErr *exec.ExitError
		if errors.As(waitErr, &exitErr) {
			return output, fmt.Errorf("命令退出码 %d", exitErr.ExitCode())
		}
		return output, fmt.Errorf("命令执行失败: %w", waitErr)
	}
	return output, nil
}

// newShellCommand 按平台选择解释器。Windows 用 cmd.exe，其余用 /bin/sh。
func newShellCommand(ctx context.Context, command string) *exec.Cmd {
	if runtime.GOOS == "windows" {
		return exec.CommandContext(ctx, "cmd", "/C", command)
	}
	return exec.CommandContext(ctx, "/bin/sh", "-c", command)
}

// limitedBuffer 是带上限的字节缓冲，写满后丢弃后续内容并记录截断标记。
type limitedBuffer struct {
	buf       bytes.Buffer
	limit     int
	truncated bool
}

func newLimitedBuffer(limit int) *limitedBuffer {
	if limit <= 0 {
		limit = defaultMaxOutputBytes
	}
	return &limitedBuffer{limit: limit}
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	remaining := b.limit - b.buf.Len()
	if remaining <= 0 {
		b.truncated = true
		return len(p), nil
	}
	if len(p) > remaining {
		b.buf.Write(p[:remaining])
		b.truncated = true
		return len(p), nil
	}
	b.buf.Write(p)
	return len(p), nil
}

func (b *limitedBuffer) String() string { return b.buf.String() }

func (b *limitedBuffer) Truncated() bool { return b.truncated }
