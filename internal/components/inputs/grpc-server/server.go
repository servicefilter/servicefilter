package grpcserver

import (
	"context"
	"fmt"
	"log"
	"net"
	"os"
	"strings"

	"github.com/servicefilter/servicefilter-go/internal/components/commons"
	"github.com/servicefilter/servicefilter-go/internal/utils"
	"github.com/servicefilter/servicefilter-go/pkg/api/consts"
	"github.com/servicefilter/servicefilter-go/pkg/components/inputs"
	"github.com/servicefilter/servicefilter-go/pkg/components/interceptors"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

type GrpcServer struct {
	server        *grpc.Server
	streamHandler interceptors.ServicefilterStreamHandler
}

type GrpcServerMetadata struct {
	Address string `mapstructure:"address"`
}

func NewGrpcServer() *GrpcServer {
	return &GrpcServer{}
}

func (grpcServer *GrpcServer) Init(ctx context.Context, cmetadata inputs.Metadata, streamHandler interceptors.ServicefilterStreamHandler) error {
	var grpcServerMetadata GrpcServerMetadata
	err := utils.DecodeMetadata(cmetadata, &grpcServerMetadata)
	if err != nil {
		log.Fatalf("%s", err)
	}

	grpcServer.streamHandler = streamHandler
	grpcServer.server = grpc.NewServer(
		grpc.ForceServerCodec(&commons.ByteCodec{}),
		grpc.UnknownServiceHandler(func(_ interface{}, stream grpc.ServerStream) error {
			md, ok := metadata.FromIncomingContext(stream.Context())
			if !ok {
				return status.Error(codes.Internal, "The metadata not exists")
			}

			appIDs, ok := md[consts.AppIDKey]
			if !ok || len(appIDs) == 0 || appIDs[0] == "" {
				return status.Error(codes.Internal, fmt.Sprintf("%s not exists in metadata", consts.AppIDKey))
			}
			md = md.Copy()

			return grpcServer.streamHandler(&md, stream)
		}),
	)

	removeUDSFile := func() {}
	var network, address string
	if strings.HasPrefix(grpcServerMetadata.Address, "unix://") {
		network = "unix"
		address = strings.TrimPrefix(grpcServerMetadata.Address, "unix://")
		removeUDSFile = func() { os.Remove(address) }
	} else {
		network = "tcp"
		address = strings.TrimPrefix(grpcServerMetadata.Address, "tcp://")
	}

	lis, err := net.Listen(network, address)
	if err != nil {
		log.Fatalf("%s strart listen error: %s", "grpc-server", err)
	}

	go func() {
		defer removeUDSFile()
		err := grpcServer.server.Serve(lis)
		if err != nil {
			log.Fatalf("start grpc server fatal: %s", err)
		}
	}()

	return nil
}

func (grpcServer *GrpcServer) Read(ctx context.Context) error {

	return nil
}

func (grpcServer *GrpcServer) Close() error {

	grpcServer.server.GracefulStop()
	return nil
}
