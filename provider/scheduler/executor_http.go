package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// HTTPJobConfig 是自定义 HTTP 任务的脚本配置。
type HTTPJobConfig struct {
	Method        string            `json:"method"`
	URL           string            `json:"url"`
	Headers       map[string]string `json:"headers"`
	Body          string            `json:"body"`
	ContentType   string            `json:"contentType"`
	SuccessStatus []int             `json:"successStatus"`
}

// parseHTTPConfig 读取并校验脚本配置。
func parseHTTPConfig(raw string) (HTTPJobConfig, error) {
	var cfg HTTPJobConfig
	if strings.TrimSpace(raw) == "" {
		return cfg, errors.New("HTTP 任务缺少脚本配置")
	}
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return cfg, fmt.Errorf("HTTP 任务配置无法解析: %w", err)
	}
	cfg.Method = strings.ToUpper(strings.TrimSpace(cfg.Method))
	if cfg.Method == "" {
		cfg.Method = http.MethodGet
	}
	cfg.URL = strings.TrimSpace(cfg.URL)
	if cfg.URL == "" {
		return cfg, errors.New("请填写请求地址")
	}
	parsed, err := url.Parse(cfg.URL)
	if err != nil {
		return cfg, fmt.Errorf("请求地址无效: %w", err)
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return cfg, errors.New("请求地址只支持 http 或 https")
	}
	if parsed.Host == "" {
		return cfg, errors.New("请求地址缺少主机名")
	}
	return cfg, nil
}

// ValidateHTTPConfig 供管理端保存前校验脚本配置。
func ValidateHTTPConfig(raw string) error {
	_, err := parseHTTPConfig(raw)
	return err
}

// hostAllowed 判断主机是否在允许列表内。空列表表示不限制。
func (m *Manager) hostAllowed(host string) bool {
	if len(m.cfg.HTTPAllowedHosts) == 0 {
		return true
	}
	host = strings.ToLower(host)
	for _, allowed := range m.cfg.HTTPAllowedHosts {
		if allowed == "*" || host == allowed || strings.HasSuffix(host, "."+allowed) {
			return true
		}
	}
	return false
}

func (m *Manager) httpClientFor() *http.Client {
	client := &http.Client{
		Timeout: 0,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return errors.New("重定向次数超过 10 次")
			}
			if !m.hostAllowed(req.URL.Hostname()) {
				return fmt.Errorf("重定向目标 %s 不在允许的主机列表内", req.URL.Host)
			}
			return nil
		},
	}
	return client
}

// execHTTP 发起一次 HTTP 请求，返回状态行与响应体。
func (m *Manager) execHTTP(ctx context.Context, job *Job) (string, error) {
	cfg, err := parseHTTPConfig(job.ScriptConfig)
	if err != nil {
		return "", err
	}

	parsed, _ := url.Parse(cfg.URL)
	if !m.hostAllowed(parsed.Hostname()) {
		return "", fmt.Errorf("请求地址 %s 不在允许的主机列表内", parsed.Host)
	}

	var body io.Reader
	if cfg.Body != "" {
		body = strings.NewReader(cfg.Body)
	}
	req, err := http.NewRequestWithContext(ctx, cfg.Method, cfg.URL, body)
	if err != nil {
		return "", fmt.Errorf("构造请求失败: %w", err)
	}
	for key, value := range cfg.Headers {
		req.Header.Set(key, value)
	}
	if cfg.ContentType != "" && req.Header.Get("Content-Type") == "" {
		req.Header.Set("Content-Type", cfg.ContentType)
	}
	if cfg.Body != "" && req.Header.Get("Content-Type") == "" {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := m.httpClientFor().Do(req)
	if err != nil {
		return "", fmt.Errorf("请求失败: %w", err)
	}
	defer resp.Body.Close()

	limit := int64(m.cfg.MaxOutputBytes)
	raw, readErr := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if readErr != nil {
		return "", fmt.Errorf("读取响应失败: %w", readErr)
	}
	truncated := int64(len(raw)) > limit
	if truncated {
		raw = raw[:limit]
	}

	output := fmt.Sprintf("%s %s -> %d %s\n%s",
		cfg.Method, cfg.URL, resp.StatusCode, http.StatusText(resp.StatusCode), string(raw))
	if truncated {
		output += "\n\n[响应体超过 " + strconv.Itoa(int(limit)) + " 字节，已截断]"
	}

	if !httpStatusAccepted(resp.StatusCode, cfg.SuccessStatus) {
		return output, fmt.Errorf("响应状态码 %d 不属于成功范围", resp.StatusCode)
	}
	return output, nil
}

// httpStatusAccepted 判断状态码是否算成功：未配置时 2xx 都算成功。
func httpStatusAccepted(code int, accepted []int) bool {
	if len(accepted) == 0 {
		return code >= 200 && code < 300
	}
	for _, item := range accepted {
		if item == code {
			return true
		}
	}
	return false
}
