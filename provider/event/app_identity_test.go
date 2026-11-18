package event

import (
	"testing"
)

// TestStreamKeyForApp 校验每个应用拿到独立的 Stream key，避免多应用共用一条通道。
func TestStreamKeyForApp(t *testing.T) {
	cases := []struct {
		app  string
		want string
	}{
		{"owl-device", DefaultRedisStreamKey + ":owl-device"},
		{"Bit-Labs", DefaultRedisStreamKey + ":bit-labs"},
		{"owl_cms", DefaultRedisStreamKey + ":owl_cms"},
		{" has space ", DefaultRedisStreamKey + ":has-space"},
	}
	for _, c := range cases {
		if got := StreamKeyForApp(c.app); got != c.want {
			t.Fatalf("StreamKeyForApp(%q) = %q, 期望 %q", c.app, got, c.want)
		}
	}

	// 不同应用必须得到不同 key，这是应用隔离的前提
	if StreamKeyForApp("owl-cms") == StreamKeyForApp("owl-comment") {
		t.Fatal("两个应用拿到了相同的 Stream key")
	}
}

// TestExchangeForApp 校验 RabbitMQ 交换机同样按应用隔离。
func TestExchangeForApp(t *testing.T) {
	got := ExchangeForApp("owl-device")
	want := DefaultExchange + ":owl-device"
	if got != want {
		t.Fatalf("ExchangeForApp = %q, 期望 %q", got, want)
	}
}
