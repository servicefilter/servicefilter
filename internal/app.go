package internal

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"

	_ "github.com/servicefilter/servicefilter-go/cmd/servicefilter/components/inputs"
	_ "github.com/servicefilter/servicefilter-go/cmd/servicefilter/components/interceptors"
	_ "github.com/servicefilter/servicefilter-go/cmd/servicefilter/components/outputs"
	chaininterceptor "github.com/servicefilter/servicefilter-go/internal/components/interceptors/chain-interceptor"
	"github.com/servicefilter/servicefilter-go/pkg/components/inputs"
	"github.com/servicefilter/servicefilter-go/pkg/components/interceptors"
	"github.com/servicefilter/servicefilter-go/pkg/components/metadata"
	"github.com/servicefilter/servicefilter-go/pkg/components/outputs"

	yaml "gopkg.in/yaml.v3"
)

type Metadata struct {
}

type Config struct {
	Inbound  InboundPipeline  `yaml:"inbound"`
	Outbound OutboundPipeline `yaml:"outbound"`
}

type InboundPipeline struct {
	Inputs       []ComponentBase `yaml:"inputs"`
	Interceptors []ComponentBase `yaml:"interceptors"`
	Outputs      ComponentBase   `yaml:"outputs"`
}

type OutboundPipeline struct {
	Inputs         ComponentBase   `yaml:"inputs"`
	Interceptors   []ComponentBase `yaml:"interceptors"`
	Outputs        []ComponentBase `yaml:"outputs"`
	Service2Output *Service2Output `yaml:"service-2-output"`
}

type ComponentBase struct {
	Component string            `yaml:"component"`
	ID        string            `yaml:"id"`
	Config    map[string]string `yaml:"config,omitempty"`
}

type Service2Output struct {
	DefaultOutput string            `yaml:"default-output"`
	ServiceOutput map[string]string `yaml:"service-output"`
}

func Run() {

	ctx := context.Background()
	cfg, err := LoadConfig("../../config.yaml")
	if err != nil {
		panic(err)
	}

	BuildOutbound(ctx, cfg)
	BuildInbound(ctx, cfg)

	stopCh := make(chan struct{})

	go func() {
		sigCh := make(chan os.Signal, 1)
		signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
		<-sigCh
		close(stopCh)
	}()

	<-stopCh
}

func LoadConfig(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}

	var cfg Config
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("parse config: %w", err)
	}

	return &cfg, nil
}

func BuildInbound(ctx context.Context, config *Config) {

	boundConfig := config.Inbound
	outputsConfig := boundConfig.Outputs
	outputsInstance, err := outputs.DefaultRegistry.CreateOutput(outputsConfig.Component, "", outputsConfig.ID)
	if err != nil {
		log.Fatalf("build inbound outputs error: %s", err)
	}
	outputMetadata := outputs.Metadata{Base: metadata.Base{
		ID:     outputsConfig.ID,
		Config: outputsConfig.Config,
	}}

	outputsInstance.Init(ctx, outputMetadata)

	interceptorsConfig := boundConfig.Interceptors
	interceptorInstances := make([]interceptors.ServicefilterInterceptor, 0, len(interceptorsConfig))
	for _, interceptorConfig := range interceptorsConfig {
		instance, err := interceptors.DefaultRegistry.CreateInterceptor(interceptorConfig.Component, "", interceptorConfig.ID)
		if err != nil {

		}
		interceptorInstances = append(interceptorInstances, instance)
	}

	chaininterceptor.Service2Input = outputsInstance
	finalStreamHandler := chaininterceptor.ServicefilterInBoundStreamHandler
	streamHandler := chaininterceptor.ChainStreamInterceptors(interceptorInstances, finalStreamHandler)

	inputsConfig := boundConfig.Inputs
	inputsInstances := make([]inputs.ServicefilterInput, len(inputsConfig))
	for _, inputConfig := range inputsConfig {
		instance, err := inputs.DefaultRegistry.CreateInput(inputConfig.Component, "", inputConfig.ID)
		if err != nil {

		}
		inputMetadata := inputs.Metadata{Base: metadata.Base{
			ID:     inputConfig.ID,
			Config: inputConfig.Config,
		}}
		instance.Init(ctx, inputMetadata, streamHandler)
		inputsInstances = append(inputsInstances, instance)
	}

}

func BuildOutbound(ctx context.Context, config *Config) {

	boundConfig := config.Outbound
	outputsConfig := boundConfig.Outputs
	outputsInstances := make(map[string]outputs.ServicefilterOutput, len(outputsConfig))
	for _, outputConfig := range outputsConfig {
		outputsInstance, err := outputs.DefaultRegistry.CreateOutput(outputConfig.Component, "", outputConfig.ID)
		if err != nil {
			log.Fatalf("build outbound outputs error: %s", err)
		}
		outputMetadata := outputs.Metadata{Base: metadata.Base{
			ID:     outputConfig.ID,
			Config: outputConfig.Config,
		}}
		outputsInstance.Init(ctx, outputMetadata)
		outputsInstances[outputConfig.ID] = outputsInstance
	}

	interceptorsConfig := boundConfig.Interceptors
	interceptorInstances := make([]interceptors.ServicefilterInterceptor, 0, len(interceptorsConfig))
	for _, interceptorConfig := range interceptorsConfig {
		instance, err := interceptors.DefaultRegistry.CreateInterceptor(interceptorConfig.Component, "", interceptorConfig.ID)
		if err != nil {

		}
		interceptorInstances = append(interceptorInstances, instance)
	}

	service2OutputConfig := config.Outbound.Service2Output
	service2OutputInstance := make(map[string]outputs.ServicefilterOutput)
	for k, v := range service2OutputConfig.ServiceOutput {
		if v == "" {
			v = service2OutputConfig.DefaultOutput
		}
		instance, ok := outputsInstances[v]
		if !ok {

		}
		service2OutputInstance[k] = instance
	}
	chaininterceptor.Service2Output = service2OutputInstance
	finalStreamHandler := chaininterceptor.ServicefilterOutBoundStreamHandler
	streamHandler := chaininterceptor.ChainStreamInterceptors(interceptorInstances, finalStreamHandler)

	inputsConfig := boundConfig.Inputs
	instance, err := inputs.DefaultRegistry.CreateInput(inputsConfig.Component, "", inputsConfig.ID)
	if err != nil {

	}
	inputMetadata := inputs.Metadata{Base: metadata.Base{
		ID:     inputsConfig.ID,
		Config: inputsConfig.Config,
	}}
	instance.Init(ctx, inputMetadata, streamHandler)

}
