package echo

import (
	"context"
	"io"

	"github.com/servicefilter/servicefilter-go/pkg/components/outputs"

	"google.golang.org/grpc"
)

type Echo struct {
}

func NewEcho() *Echo {
	return &Echo{}
}

func (grpcClient *Echo) Init(ctx context.Context, metadata outputs.Metadata) error {

	return nil
}

func (e *Echo) Invoke(stream grpc.ServerStream) error {
	for {
		var data []byte
		if err := stream.RecvMsg(&data); err != nil {
			if err == io.EOF {
				return nil
			}
			return err
		}
		if err := stream.SendMsg(data); err != nil {
			return err
		}
	}
}

func (grpcClient *Echo) Close() error {

	return nil
}
