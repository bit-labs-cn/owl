package conf

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSupplementOAuth2ScopesKeepsExistingValues(t *testing.T) {
	embedded := `
gitee:
  enable: false
  name: "Gitee"
  client-id: ""
  client-secret: ""
  redirect-url: "https://example/oauth2/gitee/callback"
  scopes: ""

github:
  enable: false
  name: "GitHub"
  client-id: ""
  client-secret: ""
  redirect-url: "https://example/oauth2/github/callback"
  scopes: ""

google:
  enable: false
  name: "Google"
  client-id: ""
  client-secret: ""
  redirect-url: "https://example/oauth2/google/callback"
  scopes: ""

owl:
  enable: false
  name: "统一身份认证"
  client-id: ""
  client-secret: ""
  redirect-url: "https://example/oauth2/owl/callback"
  scopes: "openid profile email phone"
  user-info-url: "http://127.0.0.1:8080/api/v1/oauth/userinfo"
  endpoint:
    auth-url: "http://127.0.0.1:8080/api/v1/oauth/authorize"
    token-url: "http://127.0.0.1:8080/api/v1/oauth/token"
    auth-style: in-params
`
	disk := `
gitee:
  enable: false
  name: "Gitee"
  client-id: ""
  client-secret: ""
  redirect-url: "https://example/oauth2/gitee/callback"

github:
  enable: true
  name: "My GitHub"
  client-id: "id"
  client-secret: "secret"
  redirect-url: "https://example/oauth2/github/callback"

google:
  enable: false
  name: "Google"
  client-id: ""
  client-secret: ""
  redirect-url: "https://example/oauth2/google/callback"

owl:
  enable: true
  name: "比特实验室"
  client-id: "cli"
  client-secret: "sec"
  redirect-url: "http://192.168.0.17:8080/oauth2/owl/callback"
  scopes: "openid profile"

  user-info-url: "http://192.168.0.17:8081/api/v1/oauth/userinfo"
  endpoint:
    auth-url: "http://192.168.0.17:8081/api/v1/oauth/authorize"
    token-url: "http://192.168.0.17:8081/api/v1/oauth/token"
    auth-style: in-params
`
	want := `
gitee:
  enable: false
  name: "Gitee"
  client-id: ""
  client-secret: ""
  redirect-url: "https://example/oauth2/gitee/callback"
  scopes: ""

github:
  enable: true
  name: "My GitHub"
  client-id: "id"
  client-secret: "secret"
  redirect-url: "https://example/oauth2/github/callback"
  scopes: ""

google:
  enable: false
  name: "Google"
  client-id: ""
  client-secret: ""
  redirect-url: "https://example/oauth2/google/callback"
  scopes: ""

owl:
  enable: true
  name: "比特实验室"
  client-id: "cli"
  client-secret: "sec"
  redirect-url: "http://192.168.0.17:8080/oauth2/owl/callback"
  scopes: "openid profile"

  user-info-url: "http://192.168.0.17:8081/api/v1/oauth/userinfo"
  endpoint:
    auth-url: "http://192.168.0.17:8081/api/v1/oauth/authorize"
    token-url: "http://192.168.0.17:8081/api/v1/oauth/token"
    auth-style: in-params
`
	got, added, missing := mustSupplement(t, embedded, disk)
	if string(got) != trimLeadingNL(want) {
		t.Fatalf("补充结果不符\n got:\n%s\nwant:\n%s", got, trimLeadingNL(want))
	}
	wantAdded := []string{"gitee.scopes", "github.scopes", "google.scopes"}
	if strings.Join(added, ",") != strings.Join(wantAdded, ",") {
		t.Fatalf("added = %v; want %v", added, wantAdded)
	}
	if len(missing) != 0 {
		t.Fatalf("missing = %v", missing)
	}

	again, added, missing := mustSupplement(t, embedded, string(got))
	if !bytes.Equal(again, got) || len(added) != 0 || len(missing) != 0 {
		t.Fatalf("再次补充仍有变化 added=%v missing=%v\n%s", added, missing, again)
	}
}

func TestSupplementInsertsBetweenCommentedKeys(t *testing.T) {
	embedded := `
# 驱动 mysql pgsql sqlite
driver: mysql
# 端口
port: 5432
# 数据库名
database: app
`
	disk := `
# 驱动 mysql pgsql sqlite
driver: mysql
# 数据库名
database: kept
`
	want := `
# 驱动 mysql pgsql sqlite
driver: mysql
# 端口
port: 5432
# 数据库名
database: kept
`
	got, added, missing := mustSupplement(t, embedded, disk)
	if string(got) != trimLeadingNL(want) {
		t.Fatalf("补充结果不符\n got:\n%s\nwant:\n%s", got, trimLeadingNL(want))
	}
	if strings.Join(added, ",") != "port" || len(missing) != 0 {
		t.Fatalf("added=%v missing=%v", added, missing)
	}
}

func TestSupplementKeepsBlockScalarAndSequenceIntact(t *testing.T) {
	embedded := `
desc: |
  hello
  world
hooks:
  - a
  - b
port: 1
name: app
`
	disk := `
desc: |
  hello
  world
hooks:
  - a
  - b
name: kept
`
	want := `
desc: |
  hello
  world
hooks:
  - a
  - b
port: 1
name: kept
`
	got, added, _ := mustSupplement(t, embedded, disk)
	if string(got) != trimLeadingNL(want) {
		t.Fatalf("补充结果不符\n got:\n%s\nwant:\n%s", got, trimLeadingNL(want))
	}
	if strings.Join(added, ",") != "port" {
		t.Fatalf("added = %v", added)
	}
}

func TestSupplementNestedKeyAndDoesNotOverwrite(t *testing.T) {
	embedded := `
owl:
  enable: false
  scopes: "openid"
  endpoint:
    auth-url: a
    token-url: b
    device-auth-url: d
    auth-style: in-params
`
	disk := `
owl:
  enable: true
  endpoint:
    auth-url: kept-auth
    token-url: kept-token
    auth-style: in-header
`
	want := `
owl:
  enable: true
  scopes: "openid"
  endpoint:
    auth-url: kept-auth
    token-url: kept-token
    device-auth-url: d
    auth-style: in-header
`
	got, added, missing := mustSupplement(t, embedded, disk)
	if string(got) != trimLeadingNL(want) {
		t.Fatalf("补充结果不符\n got:\n%s\nwant:\n%s", got, trimLeadingNL(want))
	}
	if strings.Join(added, ",") != "owl.scopes,owl.endpoint.device-auth-url" {
		t.Fatalf("added = %v", added)
	}
	if len(missing) != 0 {
		t.Fatalf("missing = %v", missing)
	}
}

func TestSupplementPreservesCRLF(t *testing.T) {
	embedded := "a: 1\nb: 2\n"
	disk := "a: 9\r\n"
	got, added, missing := mustSupplement(t, embedded, disk)
	if string(got) != "a: 9\r\nb: 2\r\n" {
		t.Fatalf("got %q added=%v missing=%v", got, added, missing)
	}
}

func TestSupplementFlowMappingWarnsWithoutRewrite(t *testing.T) {
	embedded := `
server:
  port: 80
  host: localhost
`
	disk := "server: {port: 80}\n"
	got, added, missing := mustSupplement(t, embedded, disk)
	if string(got) != disk {
		t.Fatalf("流式映射被改写: %q", got)
	}
	if len(added) != 0 {
		t.Fatalf("added = %v", added)
	}
	if strings.Join(missing, ",") != "server.host" {
		t.Fatalf("missing = %v", missing)
	}
}

func TestSyncNewSectionAndDeletesUnknownKey(t *testing.T) {
	embedded := `
a: 1
b:
  d: 2
c: 3
`
	disk := `
# 自定义
custom: 9
a: 1
c: 3
`
	// 模板是权威：custom 不在模板里，连同它的注释一起删掉
	want := `
a: 1
b:
  d: 2
c: 3
`
	out, res, err := syncYAML([]byte(trimLeadingNL(embedded)), []byte(trimLeadingNL(disk)))
	if err != nil {
		t.Fatalf("syncYAML: %v", err)
	}
	if string(out) != trimLeadingNL(want) {
		t.Fatalf("同步结果不符\n got:\n%s\nwant:\n%s", out, trimLeadingNL(want))
	}
	if strings.Join(res.added, ",") != "b" {
		t.Fatalf("added = %v", res.added)
	}
	if len(res.removed) != 1 || res.removed[0].path != "custom" || res.removed[0].value != "9" {
		t.Fatalf("removed = %+v", res.removed)
	}
}

func TestValidateConfigKeysWritesAndIsIdempotent(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "oauth2.yaml")
	if err := os.WriteFile(path, []byte("a: 1\n"), 0644); err != nil {
		t.Fatal(err)
	}
	ValidateConfigKeys("演示", "oauth2.yaml", "a: 1\nb: 2\n", dir)
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "a: 1\nb: 2\n" {
		t.Fatalf("got %q", got)
	}
	ValidateConfigKeys("演示", "oauth2.yaml", "a: 1\nb: 2\n", dir)
	again, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(again, got) {
		t.Fatalf("第二次启动改写了文件: %q", again)
	}
}

func TestValidateConfigKeysDoesNotCreateOrClobber(t *testing.T) {
	dir := t.TempDir()
	ValidateConfigKeys("演示", "missing.yaml", "a: 1\n", dir)
	if _, err := os.Stat(filepath.Join(dir, "missing.yaml")); !os.IsNotExist(err) {
		t.Fatal("不存在的配置文件被创建了")
	}

	path := filepath.Join(dir, "bad.yaml")
	original := []byte(":\n  - [")
	if err := os.WriteFile(path, original, 0644); err != nil {
		t.Fatal(err)
	}
	ValidateConfigKeys("演示", "bad.yaml", "a: 1\n", dir)
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, original) {
		t.Fatalf("非法 YAML 被改写: %q", got)
	}
}

func mustSupplement(t *testing.T, embedded, disk string) ([]byte, []string, []string) {
	t.Helper()
	got, added, missing, err := supplementYAML([]byte(trimLeadingNL(embedded)), []byte(trimLeadingNL(disk)))
	if err != nil {
		t.Fatalf("supplementYAML: %v", err)
	}
	return got, added, missing
}

func trimLeadingNL(s string) string {
	return strings.TrimPrefix(s, "\n")
}

// mustSync 是一层薄封装：只关心输出与结果，避免每个用例重复处理 error。
func mustSync(t *testing.T, embedded, disk string) (string, syncResult) {
	t.Helper()
	out, res, err := syncYAML([]byte(trimLeadingNL(embedded)), []byte(trimLeadingNL(disk)))
	if err != nil {
		t.Fatalf("syncYAML: %v", err)
	}
	return string(out), res
}

func TestSyncAddsMissingHeadComment(t *testing.T) {
	embedded := `
# 端口
port: 5432
name: app
`
	disk := `
port: 5432
name: kept
`
	want := `
# 端口
port: 5432
name: kept
`
	got, res := mustSync(t, embedded, disk)
	if got != trimLeadingNL(want) {
		t.Fatalf("补充注释结果不符\n got:\n%s\nwant:\n%s", got, trimLeadingNL(want))
	}
	if strings.Join(res.synced, ",") != "port" {
		t.Fatalf("synced = %v", res.synced)
	}

	// 再同步一次必须零变更：注释已经完全一致，不该反复改文件
	again, resAgain := mustSync(t, embedded, got)
	if again != got {
		t.Fatalf("重复同步改写了文件\n got:\n%s", again)
	}
	if len(resAgain.synced)+len(resAgain.added)+len(resAgain.removed) != 0 {
		t.Fatalf("重复同步仍报变更: %+v", resAgain)
	}
}

func TestSyncOverwritesHeadComment(t *testing.T) {
	embedded := `
# 新注释
key: 1
`
	disk := `
# 旧注释
key: 2
`
	want := `
# 新注释
key: 2
`
	got, res := mustSync(t, embedded, disk)
	if got != trimLeadingNL(want) {
		t.Fatalf("注释覆盖结果不符\n got:\n%s\nwant:\n%s", got, trimLeadingNL(want))
	}
	if strings.Join(res.synced, ",") != "key" {
		t.Fatalf("synced = %v", res.synced)
	}
}

func TestSyncDropsCommentAbsentFromTemplate(t *testing.T) {
	embedded := `
key: 1
`
	disk := `
# 用户自己加的注释
key: 2
`
	want := `
key: 2
`
	got, _ := mustSync(t, embedded, disk)
	if got != trimLeadingNL(want) {
		t.Fatalf("多余注释未被删除\n got:\n%s\nwant:\n%s", got, trimLeadingNL(want))
	}
}

func TestSyncLineComments(t *testing.T) {
	embedded := `
a: 1 # 新
b: 2
`
	disk := `
a: 1 # 旧
b: 2 # 多余
`
	want := `
a: 1 # 新
b: 2
`
	got, _ := mustSync(t, embedded, disk)
	if got != trimLeadingNL(want) {
		t.Fatalf("行尾注释同步不符\n got:\n%s\nwant:\n%s", got, trimLeadingNL(want))
	}
}

func TestSyncDeletesNestedSectionAndSequence(t *testing.T) {
	embedded := `
keep: 1
tail: 2
`
	disk := `
keep: 1
legacy:
  a: 1
  b: 2
items:
  - x
  - y
tail: 2
`
	want := `
keep: 1
tail: 2
`
	got, res := mustSync(t, embedded, disk)
	if got != trimLeadingNL(want) {
		t.Fatalf("删除结果不符\n got:\n%s\nwant:\n%s", got, trimLeadingNL(want))
	}
	if len(res.removed) != 2 {
		t.Fatalf("removed = %+v", res.removed)
	}
	if res.removed[0].path != "legacy" || res.removed[1].path != "items" {
		t.Fatalf("removed = %+v", res.removed)
	}
	for _, item := range res.removed {
		if item.value != "整个配置段" {
			t.Fatalf("%s 的值描述应为整个配置段，实际 %q", item.path, item.value)
		}
	}
}

func TestSyncDoesNotLeaveDoubleBlankLines(t *testing.T) {
	embedded := `
a: 1
c: 3
`
	disk := `
a: 1

b: 2

c: 3
`
	want := `
a: 1

c: 3
`
	got, _ := mustSync(t, embedded, disk)
	if got != trimLeadingNL(want) {
		t.Fatalf("删除后空行不符\n got:\n%q\nwant:\n%q", got, trimLeadingNL(want))
	}
}

func TestSyncKeepsDiskValueOnTypeConflict(t *testing.T) {
	embedded := `
server:
  port: 80
`
	disk := "server: 1\n"
	got, res := mustSync(t, embedded, disk)
	if got != disk {
		t.Fatalf("结构冲突时不该改写文件: %q", got)
	}
	if strings.Join(res.conflicted, ",") != "server" {
		t.Fatalf("conflicted = %v", res.conflicted)
	}
}

func TestSyncKeepsValuesOfEveryShape(t *testing.T) {
	embedded := `
desc: |
  hello
  world
hooks:
  - a
  - b
nested:
  keep: 1
name: template
`
	disk := `
desc: |
  custom
  body
hooks:
  - only
nested:
  keep: 99
name: kept
`
	got, res := mustSync(t, embedded, disk)
	if got != trimLeadingNL(disk) {
		t.Fatalf("本机值被改写\n got:\n%s\nwant:\n%s", got, trimLeadingNL(disk))
	}
	if len(res.added)+len(res.removed)+len(res.synced)+len(res.conflicted) != 0 {
		t.Fatalf("不该有任何变更: %+v", res)
	}
}

func TestValidateConfigKeysWritesReportAndBackup(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "demo.yaml")
	original := "# 旧\nlegacy: true\nkeep: 1\n"
	if err := os.WriteFile(path, []byte(original), 0644); err != nil {
		t.Fatal(err)
	}

	embedded := "keep: 1\nother: 2\n"
	ValidateConfigKeys("演示提供者", "demo.yaml", embedded, dir)

	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := "keep: 1\nother: 2\n"
	if string(got) != want {
		t.Fatalf("同步结果不符\n got: %q\nwant: %q", got, want)
	}

	report, err := os.ReadFile(filepath.Join(dir, migrationReportFile))
	if err != nil {
		t.Fatalf("缺少迁移报告: %v", err)
	}
	text := string(report)
	for _, wantPart := range []string{"配置同步记录", "demo.yaml", "演示提供者", "legacy", "true"} {
		if !strings.Contains(text, wantPart) {
			t.Fatalf("报告缺少 %q\n%s", wantPart, text)
		}
	}

	backups, err := os.ReadDir(filepath.Join(dir, configBackupDir))
	if err != nil {
		t.Fatalf("缺少备份目录: %v", err)
	}
	if len(backups) != 1 {
		t.Fatalf("备份文件数 = %d, 期望 1", len(backups))
	}
	backupPath := filepath.Join(dir, configBackupDir, backups[0].Name())
	backup, err := os.ReadFile(backupPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(backup) != original {
		t.Fatalf("备份内容不是原文件: %q", backup)
	}

	// 第二次启动：内容与报告都不再变化
	beforeInfo, err := os.Stat(filepath.Join(dir, migrationReportFile))
	if err != nil {
		t.Fatal(err)
	}
	ValidateConfigKeys("演示提供者", "demo.yaml", embedded, dir)
	again, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(again) != want {
		t.Fatalf("第二次启动改写了文件: %q", again)
	}
	afterInfo, err := os.Stat(filepath.Join(dir, migrationReportFile))
	if err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(filepath.Join(dir, migrationReportFile))
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != text {
		t.Fatalf("第二次启动追加了报告\n%s", after)
	}
	if !afterInfo.ModTime().Equal(beforeInfo.ModTime()) {
		t.Fatalf("第二次启动改动了报告时间戳")
	}
}

func TestValidateConfigKeysNoReportWithoutDeletion(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "demo.yaml")
	if err := os.WriteFile(path, []byte("a: 1\n"), 0644); err != nil {
		t.Fatal(err)
	}

	ValidateConfigKeys("演示", "demo.yaml", "a: 1\nb: 2\n", dir)

	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "a: 1\nb: 2\n" {
		t.Fatalf("got %q", got)
	}
	if _, err := os.Stat(filepath.Join(dir, migrationReportFile)); !os.IsNotExist(err) {
		t.Fatal("没有删除时不应生成迁移报告")
	}
	if _, err := os.Stat(filepath.Join(dir, configBackupDir)); !os.IsNotExist(err) {
		t.Fatal("没有删除时不应生成备份目录")
	}
}

func TestValidateConfigKeysKeepsExistingReportWhenNoDeletion(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "demo.yaml")
	if err := os.WriteFile(path, []byte("a: 1\n"), 0644); err != nil {
		t.Fatal(err)
	}
	reportPath := filepath.Join(dir, migrationReportFile)
	existing := "# 配置同步记录\n\n历史内容\n"
	if err := os.WriteFile(reportPath, []byte(existing), 0644); err != nil {
		t.Fatal(err)
	}

	ValidateConfigKeys("演示", "demo.yaml", "a: 1\nb: 2\n", dir)

	after, err := os.ReadFile(reportPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != existing {
		t.Fatalf("没有删除时报告被改动: %q", after)
	}
}
