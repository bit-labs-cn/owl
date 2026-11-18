package conf

import (
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	// migrationReportFile 迁移报告文件名，放在 conf 目录下便于运维查看
	migrationReportFile = "CONFIG_MIGRATION.md"
	// configBackupDir 备份目录。目录名不带 yaml 扩展名，Configure 的目录扫描不会把它当成配置加载。
	configBackupDir = ".config-backup"
)

const migrationReportHeader = `# 配置同步记录

本文件由 owl 在启动时自动维护：只有当模板删除了某个配置项、并从本机配置文件移除时才会追加记录。
被删项的旧值可从 conf/.config-backup/ 下的备份文件找回。
`

// backupConfigFile 在改动磁盘配置前留一份原文件。
func backupConfigFile(confDir, fileName string, original []byte) (string, error) {
	dir := filepath.Join(confDir, configBackupDir)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return "", err
	}
	stamp := time.Now().Format("20060102-150405")
	path := filepath.Join(dir, fileName+"."+stamp+".bak")
	if err := os.WriteFile(path, original, 0644); err != nil {
		return "", err
	}
	return path, nil
}

// appendMigrationReport 把本次被删的配置项追加到迁移报告。
// 只应在确实发生了删除时调用；没有删除时不要创建或改动这个文件。
func appendMigrationReport(confDir, providerName, fileName string, removed []removedKey) error {
	if len(removed) == 0 {
		return nil
	}
	path := filepath.Join(confDir, migrationReportFile)

	var b strings.Builder
	if _, err := os.Stat(path); os.IsNotExist(err) {
		b.WriteString(migrationReportHeader)
	}
	b.WriteString("\n## ")
	b.WriteString(time.Now().Format("2006-01-02 15:04:05"))
	b.WriteString("\n- `")
	b.WriteString(fileName)
	b.WriteString("`（")
	b.WriteString(providerName)
	b.WriteString("）\n")
	for _, item := range removed {
		b.WriteString("  - 已删除 `")
		b.WriteString(item.path)
		b.WriteString("`")
		if item.value != "" {
			b.WriteString("，原值 `")
			b.WriteString(item.value)
			b.WriteString("`")
		}
		b.WriteString("\n")
	}

	flag := os.O_APPEND | os.O_CREATE | os.O_WRONLY
	f, err := os.OpenFile(path, flag, 0644)
	if err != nil {
		return err
	}
	defer f.Close()

	if _, err := f.WriteString(b.String()); err != nil {
		return err
	}
	return f.Sync()
}
