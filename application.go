package owl

import (
	"context"
	"fmt"
	"go/types"
	"os"
	"path/filepath"
	"reflect"
	"time"
	"unsafe"

	"bit-labs.cn/owl/provider/appconf"
	"bit-labs.cn/owl/provider/validator"

	"bit-labs.cn/owl/contract/foundation"
	logContract "bit-labs.cn/owl/contract/log"
	schedulerContract "bit-labs.cn/owl/contract/scheduler"
	"bit-labs.cn/owl/provider/conf"
	"bit-labs.cn/owl/provider/event"
	"bit-labs.cn/owl/provider/log"
	"bit-labs.cn/owl/provider/otel"
	"bit-labs.cn/owl/provider/router"
	"bit-labs.cn/owl/provider/scheduler"
	"bit-labs.cn/owl/provider/setting"
	"bit-labs.cn/owl/utils"
	"github.com/spf13/cobra"
	"go.uber.org/dig"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// SubApp 子应用
type SubApp interface {
	Name() string
	RegisterRouters()
	ServiceProviders() []foundation.ServiceProvider
	Binds() []any
	// Bootstrap 引导程序
	Bootstrap()
	// RegisterMenus 注册菜单
	RegisterMenus() []*router.Menu
	// RegisterCommands 注册命令
	RegisterCommands() []*cobra.Command
	// RegisterMigrate 返回待 AutoMigrate 的 GORM model 列表
	RegisterMigrate() []any
	// BeforeMigrate AutoMigrate 前钩子（始终执行，可用于 DropColumn 等）
	BeforeMigrate(db *gorm.DB) error
	// AfterMigrate AutoMigrate 后钩子（始终执行，可用于种子数据、索引修补等）
	AfterMigrate(db *gorm.DB) error
}

const (
	version = "1.0.0"
	/**
	 * The environment file to load during bootstrapping.
	 *
	 * @var string
	 */
	environmentFile = ".env"
)

var (
	instance *Application
)

var _ foundation.Application = (*Application)(nil)

type Application struct {
	*dig.Container

	/**
	 * The base path for the owl installation.
	 *
	 * @var string
	 */
	basePath string

	bootingCallbacks []func(application foundation.Application)
	bootedCallbacks  []func(application foundation.Application)

	/**
	 * The array of terminating callbacks.
	 *
	 * @var callable[]
	 */
	terminatingCallbacks []types.Func

	/**
	 * All of the registered service providers.
	 *
	 * @var \Illuminate\Support\ServiceProvider[]
	 */
	serviceProviders []foundation.ServiceProvider

	/**
	 * The names of the loaded service providers.
	 *
	 * @var array
	 */
	loadedProviders []string

	/**
	 * The custom configuration path defined by the developer.
	 *
	 * @var string
	 */
	configPath string

	/**
	 * The custom database path defined by the developer.
	 *
	 * @var string
	 */
	databasePath string

	/**
	 * The custom language file path defined by the developer.
	 *
	 * @var string
	 */
	langPath string

	/**
	 * The custom public / web path defined by the developer.
	 *
	 * @var string
	 */
	publicPath string

	/**
	 * The custom storage path defined by the developer.
	 *
	 * @var string
	 */
	storagePath string

	/**
	 * The custom environment path defined by the developer.
	 *
	 * @var string
	 */
	environmentPath string

	/**
	 * Indicates if the application is running in the console.
	 *
	 * @var bool|null
	 */
	isRunningInConsole bool

	runDir      string
	name        string
	menuManager *router.MenuRepository
	subApps     []SubApp
	commands    []*cobra.Command
	menus           []*router.Menu
	bootedProviders map[reflect.Type]bool

	l logContract.Logger
}

func (i *Application) Version() string {
	return version
}

func (i *Application) GetBasePath() string {
	return i.basePath
}

func (i *Application) GetBootstrapPath() string {
	return i.runDir
}

func (i *Application) GetConfigPath() string {
	return i.inferDir("conf")
}

func (i *Application) GetLangPath() string {
	return i.inferDir("lang")
}

func (i *Application) GetPublicPath() string {
	return i.inferDir("public")
}

func (i *Application) GetResourcePath() string {
	return i.inferDir("resource")
}

func (i *Application) GetStoragePath() string {
	return i.inferDir("storage")
}

func (i *Application) Environment(s ...string) (string, bool) {
	//TODO implement me
	panic("implement me")
}

func (i *Application) MaintenanceMode() context.Context {
	//TODO implement me
	panic("implement me")
}

func (i *Application) IsDownForMaintenance() bool {
	//TODO implement me
	panic("implement me")
}

// IsRunningInConsole 报告当前是否以命令行方式启动。
//
// 定时任务这类后台常驻能力据此判断是否启动：命令行执行一次子命令后不应留下调度循环。
func (i *Application) IsRunningInConsole() bool {
	return i.isRunningInConsole
}

func (i *Application) Register(providers ...any) {
	for _, p := range providers {
		err := i.Provide(p)
		if err != nil {
			err = i.Invoke(func(l logContract.Logger) {
				l.Warning(err.Error())
			})
			PanicIf(err)
		}
	}
}

func (i *Application) Provide(function interface{}, opts ...dig.ProvideOption) error {
	return i.Container.Provide(function, opts...)
}
func (i *Application) Invoke(function interface{}, opts ...dig.InvokeOption) error {
	return i.Container.Invoke(function, opts...)
}

func (i *Application) Boot() {
	//TODO implement me
	panic("implement me")
}

func (i *Application) Booting(callback func(application foundation.Application)) {
	i.bootingCallbacks = append(i.bootingCallbacks, callback)
}

func (i *Application) Booted(callback func(application foundation.Application)) {
	i.bootedCallbacks = append(i.bootedCallbacks, callback)
}

func (i *Application) GetLocale() string {
	//TODO implement me
	panic("implement me")
}

func (i *Application) GetProviders(provider interface{}) []interface{} {
	//TODO implement me
	panic("implement me")
}

func (i *Application) HasBeenBootstrapped() bool {
	//TODO implement me
	panic("implement me")
}

func (i *Application) SetLocale(locale string) {
	//TODO implement me
	panic("implement me")
}

func (i *Application) Terminating(callback interface{}) foundation.Application {
	//TODO implement me
	panic("implement me")
}

func (i *Application) Terminate() {
	//TODO implement me
	panic("implement me")
}

func NewApp(apps ...SubApp) *Application {
	// 初始化雪花算法，id生成器
	err := utils.InitSnowFlakeWorker(1, 3)

	i := &Application{
		Container: dig.New(),
	}

	i.setPath()
	i.ensureConfDir()
	i.registerBaseBindings()
	i.registerBaseServiceProviders()

	PanicIf(err)

	i.subApps = apps
	return i
}

// 设置路径
func (i *Application) setPath() {
	// 获取启动当前程序的目录
	var err error
	i.runDir, err = os.Getwd()
	if err != nil {
		panic(err)
	}
	utils.PrintLnGreen(fmt.Sprintf("程序启动目录：%s ", i.runDir))

	// 获取当前可执行文件的路径
	exePath, err := os.Executable()
	if err != nil {
		panic(err)
	}

	utils.PrintLnGreen(fmt.Sprintf("程序所在目录：%s", exePath))
	i.basePath = filepath.Dir(exePath)
}

func (i *Application) ensureConfDir() {
	dir := i.GetConfigPath()
	if _, err := os.Stat(dir); os.IsNotExist(err) {
		err = os.MkdirAll(dir, 0755)
		PanicIf(err)
	}
}
func PanicIf(err error) {
	if err != nil {
		panic(err)
	}
}

// WebShell 使用Web壳(接口调用) 使用系统
func (i *Application) WebShell() {
	i.newSubApp(i.subApps...)

	err := i.Invoke(func(e *router.RouterServiceProvider) {
		e.Run()
	})
	PanicIf(err)
}

// ConsoleShell 使用命令行壳（方法调用）使用系统
func (i *Application) ConsoleShell(rootCmd *cobra.Command) {
	i.isRunningInConsole = true

	i.newSubApp(i.subApps...)

	rootCmd.AddCommand(i.commands...)
	execErr := rootCmd.Execute()
	i.shutdownTelemetry()
	cobra.CheckErr(execErr)
}

func (i *Application) shutdownTelemetry() {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := i.Invoke(func(p *otel.Provider) {
		shutErr := p.Shutdown(ctx)
		if shutErr != nil && i.l != nil {
			i.l.Error("关闭链路追踪失败", "error", shutErr)
		}
	})
	if err != nil && i.l != nil {
		i.l.Error("关闭链路追踪失败", "error", err)
	}
}

func (i *Application) ShowProviders() {
	i.l.Info("============================已注册服务提供者==========================================")
	for _, provider := range i.serviceProviders {
		providerType := reflect.TypeOf(provider).String()
		i.l.Info(providerType, provider.Description())
	}
}

func (i *Application) ShowSubApps() {
	i.l.Info("================================已加载的子应用==========================================")
	for _, app := range i.subApps {
		i.l.Info(app.Name())
	}
	i.l.Info("======================================================================================")

}

// registerBaseServiceProviders 收集框架核心 Provider 并入统一列表，同时先落盘它们的默认配置。
//
// 这里不调用 registerProviders：核心 Provider 与子应用 Provider 都在 newSubApp 里统一注册一次。
// 若此处提前注册，newSubApp 再次注册同一批构造函数会撞 dig 的 already provided 直接 panic。
// 并入同一列表后，Provider.Boot 循环也自然覆盖到核心 Provider（事件总线的发件箱 Relay 就在
// EventServiceProvider.Boot 里启动，漏掉会让 owl_outbox_events 的事件永远停在待发送）。
func (i *Application) registerBaseServiceProviders() {
	var baseProviders = []foundation.ServiceProvider{
		&conf.ConfServiceProvider{},
		&log.LogServiceProvider{},
		&otel.TraceServiceProvider{},
		&event.EventServiceProvider{},
		&scheduler.SchedulerServiceProvider{},
		&appconf.AppConfigServiceProvider{},
		&validator.ValidatorServiceProvider{},
	}

	i.serviceProviders = append(i.serviceProviders, baseProviders...)
	i.generateProviderConfigs(baseProviders...)
}

// generateProviderConfigs 将各 Provider 的 Conf() 默认配置落盘（已存在则补上缺键，不覆盖已有值）
func (i *Application) generateProviderConfigs(providers ...foundation.ServiceProvider) {
	for _, serviceProvider := range providers {
		i.injectAppInstance(serviceProvider)

		cfgFileGen := serviceProvider.Conf()
		for fileName, content := range cfgFileGen {
			confFile := i.GetConfigPath() + "/" + fileName
			_, err := os.Stat(confFile)
			if os.IsNotExist(err) {
				_ = os.WriteFile(confFile, []byte(content), 0644)
			} else {
				conf.ValidateConfigKeys(serviceProvider.Description(), fileName, content, i.GetConfigPath())
			}
		}
	}
}

// registerProviders 仅调用 Register（依赖注入工厂），不读写配置文件
func (i *Application) registerProviders(providers ...foundation.ServiceProvider) {
	for _, serviceProvider := range providers {
		i.injectAppInstance(serviceProvider)
		serviceProvider.Register()
	}
}

// initLogger 首次解析 Logger，顺带触发 NewConfigure 加载 conf 目录
func (i *Application) initLogger() {
	err := i.Invoke(func(l logContract.Logger) {
		i.l = l
	})
	PanicIf(err)
}

// collectConfigs 收集实现了 setting.Registrar 的子系统配置。Web 和命令行都会执行，且在注册路由之前。
func (i *Application) collectConfigs() {
	reg := setting.NewRegistry()
	PanicIf(i.Provide(func() *setting.Registry { return reg }))
	for _, app := range i.subApps {
		registrar, ok := app.(setting.Registrar)
		if !ok {
			continue
		}
		PanicIf(reg.Add(app.Name(), registrar.RegisterConfigs()))
	}
}

// collectJobs 收集各子系统在代码里登记的内置定时任务与可调用方法。
//
// 必须在 registerProviders 和 collectConfigs 之后执行：RegisterJobs / RegisterActions
// 通常要通过 app.Invoke 取到服务实例，早于依赖注册会直接失败；这些服务又可能依赖
// collectConfigs 里提供的 *setting.Registry，早于收集配置同样解析不出来。
// Registry 只登记、不执行，真正的排期在调度引擎 Boot 时开始。
func (i *Application) collectJobs() {
	registry := schedulerContract.NewRegistry()
	PanicIf(i.Provide(func() *schedulerContract.Registry { return registry }))
	for _, app := range i.subApps {
		registrar, ok := app.(schedulerContract.Registrar)
		if !ok {
			continue
		}
		PanicIf(registry.Add(app.Name(), registrar.RegisterJobs()...))
	}
	// 可调用方法同样在这里收集：管理端据此渲染动作目录，自定义任务通过它编排动作。
	for _, app := range i.subApps {
		registrar, ok := app.(schedulerContract.ActionRegistrar)
		if !ok {
			continue
		}
		PanicIf(registry.AddActions(app.Name(), registrar.RegisterActions()...))
	}
}

func (i *Application) initTelemetry() {
	err := i.Invoke(func(*otel.Provider) {})
	PanicIf(err)
}

func (i *Application) newSubApp(subApps ...SubApp) {
	totalStart := time.Now()

	stepStart := time.Now()
	for _, app := range subApps {
		// 为子应用注入 app 实例
		i.injectAppInstance(app)

		appStart := time.Now()
		for _, bind := range app.Binds() {
			err := i.Provide(bind)
			PanicIf(err)
		}
		i.debugStartup(fmt.Sprintf("Binds[%s]", app.Name()), appStart)

		i.commands = append(i.commands, app.RegisterCommands()...)

		i.serviceProviders = append(i.serviceProviders, app.ServiceProviders()...)
	}
	i.debugStartup("injectApp+Binds+collect", stepStart)

	// 先落盘子应用配置，再 Register；全部 Conf 就绪后再加载 Configure
	stepStart = time.Now()
	i.generateProviderConfigs(i.serviceProviders...)
	i.debugStartup("generateProviderConfigs", stepStart)

	stepStart = time.Now()
	i.registerProviders(i.serviceProviders...)
	i.debugStartup("registerProviders", stepStart)

	stepStart = time.Now()
	i.initLogger()
	i.debugStartup("initLogger", stepStart)

	stepStart = time.Now()
	i.initTelemetry()
	i.debugStartup("initTelemetry", stepStart)

	stepStart = time.Now()
	i.collectConfigs()
	i.debugStartup("collectConfigs", stepStart)

	// collectJobs 里的 RegisterJobs / RegisterActions 会解析服务实例，必须排在配置收集之后：
	// 像 SettingService 依赖的 *setting.Registry 就是在 collectConfigs 里提供的。
	stepStart = time.Now()
	i.collectJobs()
	i.debugStartup("collectJobs", stepStart)

	// 判断是否是命令行模式，非命令行模式注册路由和添加菜单
	if i.isRunningInConsole {
		stepStart = time.Now()
		for _, app := range i.subApps {
			step := fmt.Sprintf("Bootstrap[%s]", app.Name())
			i.debugStartupBegin(step)
			appStart := time.Now()
			app.Bootstrap()
			i.debugStartup(step, appStart)
		}
		i.debugStartup("Bootstrap(all)", stepStart)

	} else {
		stepStart = time.Now()
		for _, app := range i.subApps {
			step := fmt.Sprintf("RegisterRouters[%s]", app.Name())
			i.debugStartupBegin(step)
			appStart := time.Now()
			app.RegisterRouters()
			i.debugStartup(step, appStart)

			step = fmt.Sprintf("RegisterMenus[%s]", app.Name())
			i.debugStartupBegin(step)
			appStart = time.Now()
			registered := app.RegisterMenus()
			for _, menu := range registered {
				if menu == nil {
					continue
				}
				menu.SubApp = app.Name()
			}
			i.menus = append(i.menus, registered...)
			i.debugStartup(step, appStart)
		}
		i.debugStartup("RegisterRouters+Menus(all)", stepStart)

		// 将所有子应用的菜单添加到菜单管理器
		i.debugStartupBegin("AddMenu")
		stepStart = time.Now()
		i.menuManager.AddMenu(i.menus...)
		i.debugStartup("AddMenu", stepStart)

		// 启动所有子应用
		stepStart = time.Now()
		for _, app := range i.subApps {
			step := fmt.Sprintf("Bootstrap[%s]", app.Name())
			i.debugStartupBegin(step)
			appStart := time.Now()
			app.Bootstrap()
			i.debugStartup(step, appStart)
		}
		i.debugStartup("Bootstrap(all)", stepStart)
	}

	// 全部 Bootstrap 结束后，按 SubApp.RegisterMigrate / BeforeMigrate / AfterMigrate 统一迁移
	i.debugStartupBegin("runAutoMigrate")
	stepStart = time.Now()
	if err := i.Invoke(func(gdb *gorm.DB) {
		migDB := gdb.Session(&gorm.Session{Logger: gdb.Config.Logger.LogMode(logger.Error)})
		PanicIf(i.runAutoMigrate(migDB))
	}); err != nil {
		// 未注册 *gorm.DB（无 DB provider）时跳过
		if i.l != nil {
			i.l.Debug("skip AutoMigrate:", err.Error())
		}
	}
	i.debugStartup("runAutoMigrate", stepStart)

	i.bootProviders()

	// 显示信息
	i.ShowProviders()
	i.ShowSubApps()
	i.debugStartup("newSubApp(total)", totalStart)
}

// bootProviders 统一启动已收集的 ServiceProvider，并按具体类型去重，避免重复调用 Boot。
func (i *Application) bootProviders() {
	if i.bootedProviders == nil {
		i.bootedProviders = make(map[reflect.Type]bool)
	}
	stepStart := time.Now()
	// serviceProviders 已包含框架核心 Provider 与各子应用 Provider，统一在这一处 Boot。
	// 核心 Provider 的 Boot 不能省：EventServiceProvider 在这里启动发件箱 Relay。
	for _, serviceProvider := range i.serviceProviders {
		if serviceProvider == nil {
			continue
		}
		providerType := reflect.TypeOf(serviceProvider)
		if i.bootedProviders[providerType] {
			continue
		}
		step := fmt.Sprintf("Provider.Boot[%s]", serviceProvider.Description())
		i.debugStartupBegin(step)
		bootStart := time.Now()
		serviceProvider.Boot()
		i.bootedProviders[providerType] = true
		i.debugStartup(step, bootStart)
	}
	i.debugStartup("Provider.Boot(all)", stepStart)
}

// debugStartupBegin 标记启动步骤开始（卡住时看最后一条 begin 即可定位）。
func (i *Application) debugStartupBegin(step string) {
	if i.l == nil {
		return
	}
	i.l.Debug(fmt.Sprintf("startup begin %s", step))
}

// debugStartup 输出启动阶段耗时（需日志级别含 debug）。
func (i *Application) debugStartup(step string, start time.Time) {
	if i.l == nil {
		return
	}
	i.l.Debug(fmt.Sprintf("startup %s took %s", step, time.Since(start)))
}

func (i *Application) injectAppInstance(target any) {
	field := reflect.Indirect(reflect.ValueOf(target)).FieldByName("app")
	fieldPtr := unsafe.Pointer(field.UnsafeAddr())
	fieldValue := reflect.NewAt(field.Type(), fieldPtr).Elem()
	fieldValue.Set(reflect.ValueOf(i))
}

func (i *Application) registerBaseBindings() {
	err := i.Provide(func() *Application {
		return i
	}, dig.As(new(foundation.Application)))
	PanicIf(err)

	err = i.Provide(router.NewMenuRepository)
	PanicIf(err)
}

// inferDir 推断目录路径
func (i *Application) inferDir(path string) string {

	// 先尝试使用 basePath 拼接路径
	dir := filepath.Join(i.basePath, path)

	if _, err := os.Stat(dir); os.IsNotExist(err) {
		// 如果 basePath 拼接路径不存在，则尝试使用 runDir 拼接路径
		dir = filepath.Join(i.runDir, path)
	}

	return dir
}
