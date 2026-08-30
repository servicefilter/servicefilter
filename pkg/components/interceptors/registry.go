package interceptors

import (
	"fmt"
	"strings"
)

type Registry struct {
	Interceptors map[string]func() ServicefilterInterceptor
}

var DefaultRegistry *Registry = NewRegistry()

func NewRegistry() *Registry {
	return &Registry{
		Interceptors: map[string]func() ServicefilterInterceptor{},
	}
}

func (b *Registry) RegisterInterceptor(componentFactory func() ServicefilterInterceptor, names ...string) {
	for _, name := range names {
		b.Interceptors[createFullName(name)] = componentFactory
	}
}

func (b *Registry) CreateInterceptor(name, version, logName string) (ServicefilterInterceptor, error) {
	if method, ok := b.getInterceptor(name, version, logName); ok {
		return method(), nil
	}
	return nil, fmt.Errorf("couldn't find Interceptor binding %s/%s", name, version)
}

func (b *Registry) getInterceptor(name, version, logName string) (func() ServicefilterInterceptor, bool) {
	nameLower := strings.ToLower(name)
	nameLower = createFullName(nameLower)
	// versionLower := strings.ToLower(version)
	// bindingFn, ok := b.Interceptors[nameLower+"/"+versionLower]
	// if ok {
	// 	return b.wrapInterceptorFn(bindingFn, logName), true
	// }
	// if components.IsInitialVersion(versionLower) {
	// 	bindingFn, ok = b.Interceptors[nameLower]
	// 	if ok {
	// 		return b.wrapInterceptorFn(bindingFn, logName), true
	// 	}
	// }

	bindingFn, ok := b.Interceptors[nameLower]
	if ok {
		return b.wrapInterceptorFn(bindingFn, logName), true
	}

	return nil, false
}

func (b *Registry) wrapInterceptorFn(componentFactory func() ServicefilterInterceptor, logName string) func() ServicefilterInterceptor {
	return func() ServicefilterInterceptor {
		// l := b.Logger
		// if logName != "" && l != nil {
		// 	l = l.WithFields(map[string]any{
		// 		"component": logName,
		// 	})
		// }
		return componentFactory()
	}
}

func createFullName(name string) string {
	return strings.ToLower("Interceptors." + name)
}
