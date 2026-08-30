package inputs

import (
	grpcserver "github.com/servicefilter/servicefilter-go/internal/components/inputs/grpc-server"
	inputsLoader "github.com/servicefilter/servicefilter-go/pkg/components/inputs"
)

func init() {

	inputsLoader.DefaultRegistry.RegisterInput(func() inputsLoader.ServicefilterInput {
		return grpcserver.NewGrpcServer()
	}, "grpc-server")
}
