package internal

import (
	"context"
	"fmt"
	"io"
	"log"
	"net"

	"github.com/servicefilter/servicefilter-go/internal/components/commons"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
)

const servicefilter_app_id = "servicefilter-app-id"

var registeredServiceChannel = make(map[string]string)

var registeredChannelConn = make(map[string]*grpc.ClientConn)

type ChannelServiceDescribe struct {
	desc *grpc.ServiceDesc
	impl any
}

var registeredChannelServices = make(map[string]*[]ChannelServiceDescribe)

func RegisterServiceChannel(serviceName, channelName string) {
	registeredServiceChannel[serviceName] = channelName
}

func RegisteChannelConn(channelName string, conn *grpc.ClientConn) {
	registeredChannelConn[channelName] = conn
}

func StrartOutboundServer(stopCh <-chan any, outboundPort *int) {
	for k, v := range registeredChannelServices {
		conn, _ := startBizServer(stopCh, v)
		registeredChannelConn[k] = conn
	}

	outboundServer(stopCh, outboundPort)
}

func outboundServer(stopCh <-chan any, outboundPort *int) {
	lis, err := net.Listen("tcp", fmt.Sprintf(":%d", *outboundPort))
	if err != nil {
		log.Fatalf("Outbound failed to listen: %v", err)
	}
	svr := grpc.NewServer(
		grpc.ForceServerCodec(&commons.ByteCodec{}),
		grpc.UnknownServiceHandler(func(_ interface{}, stream grpc.ServerStream) error {
			md, _ := metadata.FromIncomingContext(stream.Context())
			if servicefilterAppIds, ok := md[servicefilter_app_id]; ok {
				servicefilterAppId := servicefilterAppIds[0]
				if channelName, ok := registeredServiceChannel[servicefilterAppId]; ok {
					if conn, ok := registeredChannelConn[channelName]; ok {
						return proxyHandler(stream, conn)
					}
					return status.Error(codes.Internal, fmt.Sprintf("channel %s not defign connection", channelName))
				}
				return status.Error(codes.Internal, fmt.Sprintf("service %s not defign channel", servicefilterAppId))
			}
			return status.Error(codes.Internal, fmt.Sprintf("%s not exists in metadata", servicefilter_app_id))
		}),
	)

	errCh := make(chan error, 1)
	go func() {
		errCh <- svr.Serve(lis)
	}()
	go func() {
		select {
		case err := <-errCh:
			log.Printf("Outbound Serve exited: %v", err)
		case <-stopCh:
			svr.GracefulStop()
		}
	}()

}

const bufSize = 1024 * 1024

func startBizServer(stopCh <-chan any, channelServiceDescribes *[]ChannelServiceDescribe) (*grpc.ClientConn, *grpc.Server) {
	lis := bufconn.Listen(bufSize)
	srv := grpc.NewServer()

	for _, channelServiceDescribe := range *channelServiceDescribes {
		srv.RegisterService(channelServiceDescribe.desc, channelServiceDescribe.impl)
	}

	errCh := make(chan error, 1)
	go func() {
		errCh <- srv.Serve(lis)
	}()
	log.Println("[BizServer] Started on bufconn (no real port)")

	conn, err := grpc.NewClient(
		"passthrough:///bufnet",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
			return lis.DialContext(ctx)
		}),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithDefaultCallOptions(
			grpc.ForceCodec(&commons.ByteCodec{}),
		),
	)
	if err != nil {
		log.Fatalf("Failed to create biz client: %v", err)
	}

	go func() {
		select {
		case err := <-errCh:
			log.Fatalf("BizServer exited: %v", err)
			conn.Close()
			srv.GracefulStop()
		case <-stopCh:
			conn.Close()
			srv.GracefulStop()
		}
	}()

	return conn, srv
}

func proxyHandler(stream grpc.ServerStream, bizConn *grpc.ClientConn) error {
	fullMethod, ok := grpc.MethodFromServerStream(stream)
	if !ok {
		return status.Error(codes.Internal, "failed to get method from stream")
	}
	log.Printf("[Proxy] Forwarding: %s", fullMethod)

	md, _ := metadata.FromIncomingContext(stream.Context())
	outCtx := metadata.NewOutgoingContext(stream.Context(), md)

	ctx, cancel := context.WithCancel(outCtx)
	defer cancel()

	clientStream, err := bizConn.NewStream(ctx, &grpc.StreamDesc{
		ServerStreams: true,
		ClientStreams: true,
	}, fullMethod)

	if err != nil {
		return status.Errorf(codes.Unavailable, "failed to create backend stream: %v", err)
	}

	errCh := make(chan error, 2)

	// client → backend
	go func() {
		for {
			var data []byte
			if err := stream.RecvMsg(&data); err != nil {
				if err == io.EOF {
					errCh <- clientStream.CloseSend()
					return
				}
				errCh <- err
				return
			}
			if err := clientStream.SendMsg(data); err != nil {
				errCh <- err
				return
			}
		}
	}()

	// backend → client
	go func() {
		headerSent := false
		for {
			var data []byte
			if err := clientStream.RecvMsg(&data); err != nil {
				if err == io.EOF {
					trailer := clientStream.Trailer()
					if len(trailer) > 0 {
						stream.SetTrailer(trailer)
					}
					errCh <- nil
					return
				}
				errCh <- err
				return
			}

			if !headerSent {
				if hdr, herr := clientStream.Header(); herr == nil && len(hdr) > 0 {
					stream.SendHeader(hdr)
				}
				headerSent = true
			}

			if err := stream.SendMsg(data); err != nil {
				errCh <- err
				return
			}
		}
	}()

	firstErr := <-errCh
	secondErr := <-errCh
	cancel()

	if firstErr != nil && firstErr != io.EOF {
		return firstErr
	}
	if secondErr != nil && secondErr != io.EOF {
		return secondErr
	}
	return nil
}
