package owl

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"bit-labs.cn/owl/contract/foundation"
	"bit-labs.cn/owl/provider/conf"
	"bit-labs.cn/owl/provider/event"
	"go.uber.org/dig"
)

// newTestApplication 构造一个只落到临时目录的 Application，避免测试写脏仓库里的 conf。
func newTestApplication(t *testing.T) *Application {
	t.Helper()

	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "conf"), 0o755); err != nil {
		t.Fatalf("prepare conf dir: %v", err)
	}

	return &Application{
		Container: dig.New(),
		basePath:  dir,
		runDir:    dir,
	}
}

// TestBaseProvidersJoinedIntoServiceProviders 核心 Provider 必须进入 serviceProviders。
// 只有进入这个列表，Provider.Boot 循环才会执行到它们——EventServiceProvider 就是在
// Boot 里启动发件箱 Relay 的，漏掉会让 owl_outbox_events 的事件永远停在待发送。
func TestBaseProvidersJoinedIntoServiceProviders(t *testing.T) {
	app := newTestApplication(t)
	app.registerBaseServiceProviders()

	var found bool
	for _, provider := range app.serviceProviders {
		if _, ok := provider.(*event.EventServiceProvider); ok {
			found = true
		}
	}
	if !found {
		t.Fatal("serviceProviders 里没有 EventServiceProvider，它的 Boot 不会被调用")
	}
}

// TestBaseProvidersNotRegisteredEarly 核心 Provider 只收集、不在此处注册。
// newSubApp 会对合并后的整个列表统一 registerProviders；若这里也注册，
// 第二次注册同一类型会撞 dig 的 already provided：重复项被静默丢弃，
// 启动日志里还会多出一串 WARN，并且 Logger 会被提前构造。
func TestBaseProvidersNotRegisteredEarly(t *testing.T) {
	app := newTestApplication(t)
	app.registerBaseServiceProviders()

	// 已注册过 *conf.Configure 时，这次 Provide 会返回 already provided
	if err := app.Provide(func() *conf.Configure { return nil }); err != nil {
		t.Fatalf("核心 Provider 被提前注册了: %v", err)
	}
}

type stubCountingProvider struct {
	boots   *int
	onBoot  func()
	descStr string
}

func (s *stubCountingProvider) Register()               {}
func (s *stubCountingProvider) Conf() map[string]string { return nil }
func (s *stubCountingProvider) Description() string     { return s.descStr }
func (s *stubCountingProvider) Boot() {
	if s.boots != nil {
		*s.boots++
	}
	if s.onBoot != nil {
		s.onBoot()
	}
}

// TestBootProvidersDeduplicatesSameTypeAndInstance 验证同实例及同类型多实例 Provider 仅 Boot 一次。
func TestBootProvidersDeduplicatesSameTypeAndInstance(t *testing.T) {
	app := newTestApplication(t)
	var count int
	p1 := &stubCountingProvider{boots: &count, descStr: "stub-1"}
	p2 := &stubCountingProvider{boots: &count, descStr: "stub-2"}

	app.serviceProviders = []foundation.ServiceProvider{nil, p1, p1, p2}
	app.bootProviders()
	app.bootProviders()

	if count != 1 {
		t.Fatalf("expected Boot to be called once, got %d", count)
	}
	if !app.bootedProviders[reflect.TypeOf(p1)] {
		t.Fatal("expected stubCountingProvider type to be marked as booted")
	}
}

// TestBootProvidersDoesNotMarkBootedOnPanic 验证 Boot 发生 panic 时不会误标记为已启动。
func TestBootProvidersDoesNotMarkBootedOnPanic(t *testing.T) {
	app := newTestApplication(t)
	var count int
	p := &stubCountingProvider{
		boots:   &count,
		descStr: "panic-stub",
		onBoot: func() {
			panic("boom")
		},
	}
	app.serviceProviders = []foundation.ServiceProvider{p}

	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("expected panic from Boot")
			}
		}()
		app.bootProviders()
	}()

	if app.bootedProviders[reflect.TypeOf(p)] {
		t.Fatal("expected provider not to be marked booted after panic")
	}
}
