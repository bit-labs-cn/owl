package mailer

import (
	"bytes"
	"context"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net/mail"
	"os"
	"strconv"
	"strings"
	"testing"

	mailerContract "bit-labs.cn/owl/contract/mailer"
)

// smtpLineLimit 是 RFC 5321 规定的正文单行上限。
const smtpLineLimit = 998

func testConfig() SMTPConfig {
	return SMTPConfig{Host: "smtp.example.com", Port: 587, From: "noreply@example.com", FromName: "构建通知"}
}

func assertLineLength(t *testing.T, raw []byte) {
	t.Helper()
	for i, line := range strings.Split(string(raw), "\r\n") {
		if len(line) > smtpLineLimit {
			t.Fatalf("第 %d 行长度 %d 超过 SMTP 上限 %d", i+1, len(line), smtpLineLimit)
		}
	}
}

func TestBuildMessageBodyWrapsLongSingleLine(t *testing.T) {
	html := `<p style="color:#dc2626;">` + strings.Repeat("这是一段很长的构建失败说明。", 200) + `</p>`
	msg := &mailerContract.Message{To: []string{"a@example.com"}, Subject: "构建失败", HTML: html}

	raw, err := buildMessageBody(testConfig(), "noreply@example.com", msg)
	if err != nil {
		t.Fatalf("buildMessageBody: %v", err)
	}
	assertLineLength(t, raw)

	parsed, err := mail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("解析邮件失败: %v", err)
	}
	if ct := parsed.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Fatalf("Content-Type = %q", ct)
	}
	if cte := parsed.Header.Get("Content-Transfer-Encoding"); cte != contentTransferEncoding {
		t.Fatalf("Content-Transfer-Encoding = %q; want %q", cte, contentTransferEncoding)
	}

	body, err := io.ReadAll(quotedprintable.NewReader(parsed.Body))
	if err != nil {
		t.Fatalf("解码失败: %v", err)
	}
	if got := strings.TrimSpace(string(body)); got != html {
		t.Fatalf("解码后正文与原正文不一致, got %d 字节", len(got))
	}
}

func TestBuildMessageBodyMultipartEncodesBothParts(t *testing.T) {
	msg := &mailerContract.Message{
		To:      []string{"a@example.com"},
		Subject: "构建成功",
		Body:    strings.Repeat("纯文本备用部分", 100),
		HTML:    `<p>` + strings.Repeat("很长的 HTML 正文", 150) + `</p>`,
	}

	raw, err := buildMessageBody(testConfig(), "noreply@example.com", msg)
	if err != nil {
		t.Fatalf("buildMessageBody: %v", err)
	}
	assertLineLength(t, raw)

	parsed, err := mail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("解析邮件失败: %v", err)
	}
	mediaType, params, err := mime.ParseMediaType(parsed.Header.Get("Content-Type"))
	if err != nil {
		t.Fatalf("解析 Content-Type 失败: %v", err)
	}
	if mediaType != "multipart/alternative" {
		t.Fatalf("mediaType = %q", mediaType)
	}

	reader := multipart.NewReader(parsed.Body, params["boundary"])
	var gotTypes, gotBodies []string
	for {
		part, err := reader.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("读取 part 失败: %v", err)
		}
		body, err := io.ReadAll(quotedprintable.NewReader(part))
		if err != nil {
			t.Fatalf("解码 part 失败: %v", err)
		}
		gotTypes = append(gotTypes, part.Header.Get("Content-Type"))
		gotBodies = append(gotBodies, string(body))
	}
	if len(gotBodies) != 2 {
		t.Fatalf("part 数量 = %d; want 2", len(gotBodies))
	}
	if !strings.HasPrefix(gotTypes[0], "text/plain") || !strings.HasPrefix(gotTypes[1], "text/html") {
		t.Fatalf("part 顺序不对: %v", gotTypes)
	}
	if strings.TrimSpace(gotBodies[0]) != strings.TrimSpace(msg.Body) {
		t.Fatalf("纯文本部分不一致")
	}
	if strings.TrimSpace(gotBodies[1]) != msg.HTML {
		t.Fatalf("HTML 部分不一致")
	}
}

func TestBuildMessageBodyTextOnly(t *testing.T) {
	msg := &mailerContract.Message{To: []string{"a@example.com"}, Subject: "提醒", Body: "第一行\n第二行"}
	raw, err := buildMessageBody(testConfig(), "noreply@example.com", msg)
	if err != nil {
		t.Fatalf("buildMessageBody: %v", err)
	}
	if !strings.Contains(string(raw), "Content-Type: text/plain; charset=UTF-8") {
		t.Fatalf("缺少 text/plain 头: %s", raw)
	}
	if !strings.Contains(string(raw), "Content-Transfer-Encoding: "+contentTransferEncoding) {
		t.Fatalf("缺少传输编码头: %s", raw)
	}
}

// TestSendRealSMTP 是可选的联调测试，默认跳过。
// 设置 MAILER_LIVE_TEST=1 并提供 MAILER_HOST/MAILER_PORT/MAILER_USER/MAILER_PASS/MAILER_FROM/MAILER_TO 后才会真的发信。
func TestSendRealSMTP(t *testing.T) {
	if os.Getenv("MAILER_LIVE_TEST") != "1" {
		t.Skip("未开启联调：设置 MAILER_LIVE_TEST=1 才会真的发信")
	}
	port, err := strconv.Atoi(os.Getenv("MAILER_PORT"))
	if err != nil {
		t.Fatalf("MAILER_PORT 无效: %v", err)
	}
	driver := NewSMTPDriver(&SMTPConfig{
		Host:     os.Getenv("MAILER_HOST"),
		Port:     port,
		Username: os.Getenv("MAILER_USER"),
		Password: os.Getenv("MAILER_PASS"),
		From:     os.Getenv("MAILER_FROM"),
		FromName: "构建通知",
		TLS:      true,
		StartTLS: true,
	})

	// 故意构造一整行超长 HTML，覆盖线上失败的那条路径。
	html := `<p style="color:#dc2626;font-size:16px;">构建失败</p><p>` + strings.Repeat("这是一段很长的失败说明，用来覆盖 SMTP 998 字节行宽限制。", 80) + `</p>`
	msg := &mailerContract.Message{
		To:      []string{os.Getenv("MAILER_TO")},
		Subject: "【联调】通知邮件行宽修复验证",
		Body:    "纯文本备用部分",
		HTML:    html,
	}
	if err := driver.Send(context.Background(), msg); err != nil {
		t.Fatalf("真实发信失败: %v", err)
	}
}
