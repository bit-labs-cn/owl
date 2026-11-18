package event

import (
	"context"
	"errors"
	"testing"
)

func TestNewEventPriority(t *testing.T) {
	evt, err := NewEvent("test.priority", nil, WithPriority(PriorityHigh))
	if err != nil {
		t.Fatal(err)
	}
	if evt.Priority != PriorityHigh {
		t.Fatalf("priority=%d", evt.Priority)
	}
	if _, err := NewEvent("test.priority", nil, WithPriority(EventPriority(9))); err == nil {
		t.Fatal("expected invalid priority error")
	}
}

type asHandlerPayload struct {
	UserID uint   `json:"userId"`
	Name   string `json:"name"`
}

// TestAsHandlerUnmarshal 校验强类型适配器把 payload 反序列化为目标类型。
func TestAsHandlerUnmarshal(t *testing.T) {
	var got *asHandlerPayload
	handler := AsHandler(func(ctx context.Context, payload *asHandlerPayload) error {
		got = payload
		return nil
	})

	evt := &Event{ID: "e1", Type: "test.topic", Payload: []byte(`{"userId":7,"name":"admin"}`)}
	if err := handler(context.Background(), evt); err != nil {
		t.Fatalf("handler: %v", err)
	}
	if got == nil || got.UserID != 7 || got.Name != "admin" {
		t.Fatalf("payload=%+v", got)
	}
}

// TestAsHandlerEmptyPayload 空载荷也要回调，由业务判断字段是否齐全。
func TestAsHandlerEmptyPayload(t *testing.T) {
	called := false
	handler := AsHandler(func(ctx context.Context, payload *asHandlerPayload) error {
		called = true
		return nil
	})

	if err := handler(context.Background(), &Event{ID: "e2"}); err != nil {
		t.Fatalf("handler: %v", err)
	}
	if !called {
		t.Fatal("空载荷未回调")
	}
}

// TestAsHandlerInvalidPayload 载荷无法解析时必须返回错误，交给总线重试而不是静默丢弃。
func TestAsHandlerInvalidPayload(t *testing.T) {
	handler := AsHandler(func(ctx context.Context, payload *asHandlerPayload) error { return nil })

	if err := handler(context.Background(), &Event{ID: "e3", Payload: []byte("{oops")}); err == nil {
		t.Fatal("期望反序列化错误")
	}
}

// TestAsHandlerPropagatesError 业务错误必须原样向上传递，供重试与 Inbox 记录。
func TestAsHandlerPropagatesError(t *testing.T) {
	want := errors.New("boom")
	handler := AsHandler(func(ctx context.Context, payload *asHandlerPayload) error { return want })

	if err := handler(context.Background(), &Event{ID: "e4"}); !errors.Is(err, want) {
		t.Fatalf("err=%v", err)
	}
}
