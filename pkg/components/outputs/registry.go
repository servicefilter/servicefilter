package outputs

import (
	"fmt"
	"strings"
)

type Registry struct {
	Outputs map[string]func() ServicefilterOutput
}

var DefaultRegistry *Registry = NewRegistry()

func NewRegistry() *Registry {
	return &Registry{
		Outputs: map[string]func() ServicefilterOutput{},
	}
}

func (b *Registry) RegisterOutput(componentFactory func() ServicefilterOutput, names ...string) {
	for _, name := range names {
		b.Outputs[createFullName(name)] = componentFactory
	}
}

func (b *Registry) CreateOutput(name, version, logName string) (ServicefilterOutput, error) {
	if method, ok := b.getOutput(name, version, logName); ok {
		return method(), nil
	}
	return nil, fmt.Errorf("couldn't find Output binding %s/%s", name, version)
}

func (b *Registry) getOutput(name, version, logName string) (func() ServicefilterOutput, bool) {
	nameLower := strings.ToLower(name)
	nameLower = createFullName(nameLower)
	// versionLower := strings.ToLower(version)
	// bindingFn, ok := b.Outputs[nameLower+"/"+versionLower]
	// if ok {
	// 	return b.wrapOutputFn(bindingFn, logName), true
	// }
	// if components.IsInitialVersion(versionLower) {
	// 	bindingFn, ok = b.Outputs[nameLower]
	// 	if ok {
	// 		return b.wrapOutputFn(bindingFn, logName), true
	// 	}
	// }

	bindingFn, ok := b.Outputs[nameLower]
	if ok {
		return b.wrapOutputFn(bindingFn, logName), true
	}

	return nil, false
}

func (b *Registry) wrapOutputFn(componentFactory func() ServicefilterOutput, logName string) func() ServicefilterOutput {
	return func() ServicefilterOutput {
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
	return strings.ToLower("Outputs." + name)
}
