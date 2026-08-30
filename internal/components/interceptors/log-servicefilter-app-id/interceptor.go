package logservicefilterappid

import (
	"log"

	"github.com/servicefilter/servicefilter-go/pkg/api/consts"
	"github.com/servicefilter/servicefilter-go/pkg/components/interceptors"

	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"
)

type LogServicefilterAppIDInterceptor struct {
}

func NewLogServicefilterAppID() *LogServicefilterAppIDInterceptor {
	return &LogServicefilterAppIDInterceptor{}
}

func (interceptor *LogServicefilterAppIDInterceptor) Interceptor(md *metadata.MD, ss grpc.ServerStream, handler interceptors.ServicefilterStreamHandler) error {

	appID := (*md)[consts.AppIDKey][0]
	log.Printf("%s: %s", consts.AppIDKey, appID)
	return handler(md, ss)
}

func (interceptor *LogServicefilterAppIDInterceptor) Close() error {
	return nil
}
