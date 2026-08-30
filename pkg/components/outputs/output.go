package outputs

import (
	"context"
	"io"

	"google.golang.org/grpc"
)

type ServicefilterOutput interface {
	Init(ctx context.Context, metadata Metadata) error
	Invoke(stream grpc.ServerStream) error

	io.Closer
}
