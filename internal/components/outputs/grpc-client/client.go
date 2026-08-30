package grpcclient

import (
	"context"
	"io"
	"sync"

	"github.com/servicefilter/servicefilter-go/internal/components/commons"
	"github.com/servicefilter/servicefilter-go/pkg/components/outputs"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

type GrpcClient struct {
	conn *grpc.ClientConn
}

func NewGrpcClient() *GrpcClient {
	return &GrpcClient{}
}

func (grpcClient *GrpcClient) Init(ctx context.Context, metadata outputs.Metadata) error {
	var addr = "localhost:50051"
	conn, err := grpc.NewClient(addr,
		grpc.WithDefaultCallOptions(
			grpc.ForceCodec(&commons.ByteCodec{}),
		), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return err
	}
	grpcClient.conn = conn
	return nil
}

func (grpcClient *GrpcClient) Invoke(stream grpc.ServerStream) error {

	fullMethod, ok := grpc.MethodFromServerStream(stream)
	if !ok {
		return status.Error(codes.Internal, "failed to get method from stream")
	}

	md, _ := metadata.FromIncomingContext(stream.Context())
	ctx := metadata.NewOutgoingContext(stream.Context(), md)

	var cancel context.CancelFunc
	if deadline, ok := stream.Context().Deadline(); ok {
		ctx, cancel = context.WithDeadline(ctx, deadline)
	} else {
		ctx, cancel = context.WithCancel(ctx)
	}
	defer cancel()

	clientStream, err := grpcClient.conn.NewStream(ctx, &grpc.StreamDesc{
		ServerStreams: true,
		ClientStreams: true,
	}, fullMethod)

	if err != nil {
		return status.Errorf(codes.Unavailable, "failed to create stream: %v", err)
	}

	type result struct{ err error }
	errCh := make(chan result, 2)
	var wg sync.WaitGroup
	wg.Add(2)

	// client → backend
	wg.Go(func() {
		defer wg.Done()
		for {
			var data []byte
			if err := stream.RecvMsg(&data); err != nil {
				if err == io.EOF {
					_ = clientStream.CloseSend()
					errCh <- result{nil}
					return
				}
				errCh <- result{err}
				return
			}
			if err := clientStream.SendMsg(data); err != nil {
				errCh <- result{err}
				return
			}
		}
	})

	// backend → client
	wg.Go(func() {
		defer wg.Done()
		headerSent := false
		for {
			var data []byte
			if err := clientStream.RecvMsg(&data); err != nil {
				if trailer := clientStream.Trailer(); len(trailer) > 0 {
					stream.SetTrailer(trailer)
				}
				if err == io.EOF {
					errCh <- result{nil}
					return
				}
				errCh <- result{err}
				return
			}

			// 首次收到消息时转发 header
			if !headerSent {
				if hdr, herr := clientStream.Header(); herr == nil && len(hdr) > 0 {
					_ = stream.SendHeader(hdr)
				}
				headerSent = true
			}

			if err := stream.SendMsg(data); err != nil {
				errCh <- result{err}
				return
			}
		}
	})

	go func() {
		wg.Wait()
		close(errCh)
	}()

	var firstErr, secondErr error
	for r := range errCh {
		if r.err != nil && firstErr == nil {
			firstErr = r.err
		} else if r.err != nil {
			secondErr = r.err
		}
	}

	for _, e := range []error{firstErr, secondErr} {
		if e != nil && e != io.EOF {
			return e
		}
	}
	return nil
}

func (grpcClient *GrpcClient) Close() error {
	return grpcClient.conn.Close()
}
