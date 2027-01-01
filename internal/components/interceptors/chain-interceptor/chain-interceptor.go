package chaininterceptor

import (
	"context"
	"fmt"

	"github.com/servicefilter/servicefilter-go/pkg/api/consts"
	"github.com/servicefilter/servicefilter-go/pkg/components/interceptors"
	"github.com/servicefilter/servicefilter-go/pkg/components/outputs"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

// servicefilter-app-id -> channel
var Service2Output map[string]outputs.ServicefilterOutput
var Service2Input outputs.ServicefilterOutput

func ChainStreamInterceptors(
	interceptors []interceptors.ServicefilterInterceptor,
	finalHandler interceptors.ServicefilterStreamHandler,
) interceptors.ServicefilterStreamHandler {
	// interceptor[n] → interceptor[n-1] → ... → interceptor[0] → finalHandler

	chainedHandler := finalHandler
	for i := len(interceptors) - 1; i >= 0; i-- {
		interceptor := interceptors[i]
		next := chainedHandler

		chainedHandler = func(md *metadata.MD, ss grpc.ServerStream) error {
			return interceptor.Interceptor(md, ss, next)
		}
	}
	return chainedHandler
}

func ServicefilterInBoundStreamHandler(md *metadata.MD, stream grpc.ServerStream) error {

	newCtx := metadata.NewIncomingContext(stream.Context(), *md)
	wrapped := &wrappedServerStream{
		ServerStream: stream,
		ctx:          newCtx,
	}
	return Service2Input.Invoke(wrapped)
}

func ServicefilterOutBoundStreamHandler(md *metadata.MD, stream grpc.ServerStream) error {

	// md, _ := metadata.FromIncomingContext(stream.Context())
	appIDs, ok := (*md)[consts.AppIDKey]
	if !ok || len(appIDs) == 0 || appIDs[0] == "" {
		return status.Error(codes.Internal, fmt.Sprintf("%s not exists in metadata after interceptors", consts.AppIDKey))
	}

	appID := appIDs[0]

	// TODO
	// invoker
	// single-invocation invoker(failfast)
	// retryable invoker(failover)

	// find output request struct
	// appID, md, map[string]interface{}
	// LoadBalancer (RoundRobinLoadBalancer, RandomLoadBalancer)
	// ServiceInstanceListSupplier (RetryAwareServiceInstanceListSupplier, WeightedServiceInstanceListSupplier) https://github.com/spring-cloud/spring-cloud-commons/blob/main/spring-cloud-loadbalancer/src/main/java/org/springframework/cloud/loadbalancer/core/ServiceInstanceListSupplier.java
	//  OverlayNamespaceServiceInstanceListSupplier https://github.com/seal90/overlay-namespace
	// DiscoveryClient (CompositeDiscoveryClient, OutputDiscoveryClient ...) https://github.com/spring-cloud/spring-cloud-commons/blob/main/spring-cloud-commons/src/main/java/org/springframework/cloud/client/discovery/composite/CompositeDiscoveryClient.java

	output, err := findByAppID(appID)
	if err != nil {
		return err
	}

	newCtx := metadata.NewIncomingContext(stream.Context(), *md)
	wrapped := &wrappedServerStream{
		ServerStream: stream,
		ctx:          newCtx,
	}
	return output.Invoke(wrapped)
}

func findByAppID(appID string) (outputs.ServicefilterOutput, error) {

	output, ok := Service2Output[appID]
	if !ok {
		return nil, status.Error(codes.Internal, fmt.Sprintf("There is no config output for: %s", appID))
	}
	return output, nil
}

type wrappedServerStream struct {
	grpc.ServerStream
	ctx context.Context
}

func (w *wrappedServerStream) Context() context.Context {
	return w.ctx
}
