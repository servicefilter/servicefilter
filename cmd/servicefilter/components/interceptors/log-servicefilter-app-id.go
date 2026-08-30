package interceptors

import (
	logservicefilterappid "github.com/servicefilter/servicefilter-go/internal/components/interceptors/log-servicefilter-app-id"
	interceptorsLoader "github.com/servicefilter/servicefilter-go/pkg/components/interceptors"
)

func init() {

	interceptorsLoader.DefaultRegistry.RegisterInterceptor(func() interceptorsLoader.ServicefilterInterceptor {
		return logservicefilterappid.NewLogServicefilterAppID()
	}, "log-servicefilter-app-id")
}
