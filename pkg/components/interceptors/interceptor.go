package interceptors

import (
	"io"

	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"
)

type ServicefilterInterceptor interface {
	Interceptor(md *metadata.MD, ss grpc.ServerStream, handler ServicefilterStreamHandler) error
	io.Closer
}

type ServicefilterStreamHandler func(md *metadata.MD, stream grpc.ServerStream) error

// type ServicefilterStreamInterceptor func(
// 	ss grpc.ServerStream,
// 	handler ServicefilterStreamHandler,
// ) error
