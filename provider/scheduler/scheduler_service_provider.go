package scheduler

import (
	_ "embed"

	"bit-labs.cn/owl/contract/foundation"
	"bit-labs.cn/owl/contract/log"
	schedulerContract "bit-labs.cn/owl/contract/scheduler"
	"bit-labs.cn/owl/provider/conf"
	"go.uber.org/dig"
	"gorm.io/gorm"
)

var _ foundation.ServiceProvider = (*SchedulerServiceProvider)(nil)

// SchedulerServiceProvider 提供框架级定时任务引擎。
type SchedulerServiceProvider struct {
	app foundation.Application
}

func (i *SchedulerServiceProvider) Description() string {
	return "定时任务引擎（内置任务只读，自定义 HTTP / Shell 任务）"
}

type managerParams struct {
	dig.In

	Conf     *conf.Configure
	Logger   log.Logger
	Registry *schedulerContract.Registry
	DB       *gorm.DB `optional:"true"`
}

func (i *SchedulerServiceProvider) Register() {
	i.app.Register(func(params managerParams) *Manager {
		return NewManager(params.Conf, params.Logger, params.Registry, params.DB)
	})
}

func (i *SchedulerServiceProvider) Boot() {
	// 命令行模式下不启动调度循环，避免执行完命令后残留后台协程。
	if i.app.IsRunningInConsole() {
		return
	}
	if err := i.app.Invoke(func(manager *Manager) {
		manager.Start()
	}); err != nil {
		panic(err)
	}
}

//go:embed scheduler.yaml
var schedulerYaml string

func (i *SchedulerServiceProvider) Conf() map[string]string {
	return map[string]string{
		"scheduler.yaml": schedulerYaml,
	}
}
