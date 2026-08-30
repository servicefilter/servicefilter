package outputs

import (
	grpcclient "github.com/servicefilter/servicefilter-go/internal/components/outputs/grpc-client"
	outputsLoader "github.com/servicefilter/servicefilter-go/pkg/components/outputs"
)

func init() {

	outputsLoader.DefaultRegistry.RegisterOutput(func() outputsLoader.ServicefilterOutput {
		return grpcclient.NewGrpcClient()
	}, "grpc-client")
}
