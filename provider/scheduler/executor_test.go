package scheduler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	schedulerContract "bit-labs.cn/owl/contract/scheduler"
)

func httpJobConfig(t *testing.T, cfg HTTPJobConfig) string {
	t.Helper()

	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatalf("序列化 HTTP 配置失败: %v", err)
	}
	return string(raw)
}

func TestExecHTTPReportsStatusAndBody(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("期望 POST，实际 %s", r.Method)
		}
		if r.Header.Get("X-Token") != "secret" {
			t.Errorf("请求头未带上 X-Token，实际 %q", r.Header.Get("X-Token"))
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	}))
	defer server.Close()

	m := newTestManager(t, nil, nil)
	m.cfg.MaxOutputBytes = 64

	job := &Job{
		ScriptType: int8(schedulerContract.ScriptTypeHTTP),
		ScriptConfig: httpJobConfig(t, HTTPJobConfig{
			Method:  http.MethodPost,
			URL:     server.URL,
			Headers: map[string]string{"X-Token": "secret"},
			Body:    `{"a":1}`,
		}),
	}
	output, err := m.execHTTP(context.Background(), job)
	if err != nil {
		t.Fatalf("请求应成功: %v", err)
	}
	if !strings.Contains(output, "-> 200") || !strings.Contains(output, "ok") {
		t.Fatalf("输出应包含状态码与响应体，实际 %q", output)
	}

	// 非 2xx 应算失败，但响应体仍保留在输出里，方便排查。
	failing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte("boom"))
	}))
	defer failing.Close()

	failJob := &Job{
		ScriptType:   int8(schedulerContract.ScriptTypeHTTP),
		ScriptConfig: httpJobConfig(t, HTTPJobConfig{URL: failing.URL}),
	}
	output, err = m.execHTTP(context.Background(), failJob)
	if err == nil {
		t.Fatal("500 响应应返回错误")
	}
	if !strings.Contains(output, "boom") {
		t.Fatalf("失败时也应保留响应体，实际 %q", output)
	}
}

func TestExecHTTPHonoursHostAllowList(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("ok"))
	}))
	defer server.Close()

	m := newTestManager(t, nil, nil)
	m.cfg.HTTPAllowedHosts = []string{"example.com"}

	job := &Job{
		ScriptType:   int8(schedulerContract.ScriptTypeHTTP),
		ScriptConfig: httpJobConfig(t, HTTPJobConfig{URL: server.URL}),
	}
	if _, err := m.execHTTP(context.Background(), job); err == nil {
		t.Fatal("不在允许列表内的主机应被拒绝")
	}

	m.cfg.HTTPAllowedHosts = nil
	if _, err := m.execHTTP(context.Background(), job); err != nil {
		t.Fatalf("清空允许列表后应放开限制: %v", err)
	}
}

func TestValidateHTTPConfig(t *testing.T) {
	if err := ValidateHTTPConfig(`{"url":"ftp://example.com"}`); err == nil {
		t.Fatal("非 http(s) 协议应校验失败")
	}
	if err := ValidateHTTPConfig(`{"url":""}`); err == nil {
		t.Fatal("空地址应校验失败")
	}
	if err := ValidateHTTPConfig(`{"url":"https://example.com/hook","method":"post"}`); err != nil {
		t.Fatalf("合法配置不应报错: %v", err)
	}
}

func TestExecShell(t *testing.T) {
	m := newTestManager(t, nil, nil)
	m.cfg.MaxOutputBytes = 4096

	job := &Job{
		ScriptType:   int8(schedulerContract.ScriptTypeShell),
		ScriptConfig: `{"command":"echo hello-scheduler"}`,
	}
	output, err := m.execShell(context.Background(), job)
	if err != nil {
		t.Fatalf("命令应执行成功: %v", err)
	}
	if !strings.Contains(output, "hello-scheduler") {
		t.Fatalf("输出应包含命令结果，实际 %q", output)
	}

	// 空命令在保存时就会被拒绝，执行时也应报错。
	if err := ValidateShellConfig(`{"command":""}`); err == nil {
		t.Fatal("空命令应在保存时校验失败")
	}

	m.cfg.ShellEnabled = false
	if _, err := m.execShell(context.Background(), job); err == nil {
		t.Fatal("关闭 Shell 开关后应拒绝执行")
	}
}

func TestExecShellFailureExitCode(t *testing.T) {
	m := newTestManager(t, nil, nil)

	job := &Job{
		ScriptType:   int8(schedulerContract.ScriptTypeShell),
		ScriptConfig: `{"command":"exit 3"}`,
	}
	output, err := m.execShell(context.Background(), job)
	if err == nil {
		t.Fatal("非零退出码应返回错误")
	}
	if !strings.Contains(err.Error(), "退出码 3") {
		t.Fatalf("错误信息应包含退出码，实际 %q（输出 %q）", err.Error(), output)
	}
}

func TestLimitedBufferTruncates(t *testing.T) {
	buf := newLimitedBuffer(4)
	if _, err := buf.Write([]byte("abcdef")); err != nil {
		t.Fatalf("写入失败: %v", err)
	}
	if buf.String() != "abcd" {
		t.Fatalf("应只保留前 4 字节，实际 %q", buf.String())
	}
	if !buf.Truncated() {
		t.Fatal("超出上限应标记为已截断")
	}
}
