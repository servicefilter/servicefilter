package inputs

import (
	"fmt"
	"strings"
)

type Registry struct {
	inputs map[string]func() ServicefilterInput
}

var DefaultRegistry *Registry = NewRegistry()

func NewRegistry() *Registry {
	return &Registry{
		inputs: map[string]func() ServicefilterInput{},
	}
}

func (b *Registry) RegisterInput(componentFactory func() ServicefilterInput, names ...string) {
	for _, name := range names {
		b.inputs[createFullName(name)] = componentFactory
	}
}

func (b *Registry) CreateInput(name, version, logName string) (ServicefilterInput, error) {
	if method, ok := b.getInput(name, version, logName); ok {
		return method(), nil
	}
	return nil, fmt.Errorf("couldn't find input binding %s/%s", name, version)
}

func (b *Registry) getInput(name, version, logName string) (func() ServicefilterInput, bool) {
	nameLower := strings.ToLower(name)
	nameLower = createFullName(nameLower)
	// versionLower := strings.ToLower(version)
	// bindingFn, ok := b.inputs[nameLower+"/"+versionLower]
	// if ok {
	// 	return b.wrapInputFn(bindingFn, logName), true
	// }
	// if components.IsInitialVersion(versionLower) {
	// 	bindingFn, ok = b.inputs[nameLower]
	// 	if ok {
	// 		return b.wrapInputFn(bindingFn, logName), true
	// 	}
	// }

	bindingFn, ok := b.inputs[nameLower]
	if ok {
		return b.wrapInputFn(bindingFn, logName), true
	}

	return nil, false
}

func (b *Registry) wrapInputFn(componentFactory func() ServicefilterInput, logName string) func() ServicefilterInput {
	return func() ServicefilterInput {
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
	return strings.ToLower("inputs." + name)
}
