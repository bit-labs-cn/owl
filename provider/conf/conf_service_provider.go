package conf

import (
	"bit-labs.cn/owl/contract/foundation"
)

var _ foundation.ServiceProvider = (*ConfServiceProvider)(nil)

type ConfServiceProvider struct {
	app foundation.Application
}

func (i *ConfServiceProvider) Description() string {
	return "核心服务提供者，自动加载 conf 下的所有配置文件，支持 json，yaml，toml"
}

func (i *ConfServiceProvider) Register() {
	i.app.Register(func() *Configure {
		return NewConfigure(i.app)
	})
}

func (i *ConfServiceProvider) Boot() {

}

func (i *ConfServiceProvider) Conf() map[string]string {
	return nil
}
