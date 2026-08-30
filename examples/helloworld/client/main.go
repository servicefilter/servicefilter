package main

import (
	"context"
	"flag"
	"io"
	"log"
	"time"

	pb "github.com/servicefilter/servicefilter-go/examples/helloworld/helloworld"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
)

const (
	defaultName = "world"
)

var (
	addr = flag.String("addr", "localhost:50052", "the address to connect to")
	name = flag.String("name", defaultName, "Name to greet")
)

func main() {
	servicefilter_app_id := "hello-world"
	flag.Parse()
	// Set up a connection to the server.
	conn, err := grpc.NewClient(*addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		log.Fatalf("did not connect: %v", err)
	}
	defer conn.Close()
	c := pb.NewGreeterClient(conn)

	// Unary
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	ctx = metadata.AppendToOutgoingContext(ctx, "servicefilter-app-id", servicefilter_app_id)
	defer cancel()
	r, err := c.Unary(ctx, &pb.HelloRequest{Name: *name})
	if err != nil {
		log.Fatalf("could not greet: %v", err)
	}
	log.Printf("Greeting: %s", r.GetMessage())

	// ClientStream
	ctx, cancel = context.WithTimeout(context.Background(), 10*time.Second)
	ctx = metadata.AppendToOutgoingContext(ctx, "servicefilter-app-id", servicefilter_app_id)
	defer cancel()
	clientStream, err := c.ClientStream(ctx)
	if err != nil {
		log.Fatalf("could not create stream: %v", err)
	}
	names := []string{"Monday", "Tuesday", "Thirday"}
	for _, name := range names {
		if err := clientStream.Send(&pb.HelloRequest{Name: name}); err != nil {
			log.Fatalf("failed to send: %v", err)
		}
	}

	clientReplay, err := clientStream.CloseAndRecv()
	if err != nil {
		log.Fatalf("failed to receive reply: %v", err)
	}
	log.Printf("Response: %s", clientReplay.GetMessage())

	// ServerStream
	ctx, cancel = context.WithTimeout(context.Background(), 10*time.Second)
	ctx = metadata.AppendToOutgoingContext(ctx, "servicefilter-app-id", servicefilter_app_id)
	defer cancel()
	serverStream, err := c.ServerStream(ctx, &pb.HelloRequest{Name: *name})
	if err != nil {
		log.Fatalf("could not create stream: %v", err)
	}

	for {
		reply, err := serverStream.Recv()
		if err == io.EOF {
			log.Println("Stream finished")
			break
		}
		if err != nil {
			log.Fatalf("failed to receive: %v", err)
		}
		log.Printf("Response: %s", reply.GetMessage())
	}

	// bidi
	ctx, cancel = context.WithTimeout(context.Background(), 10*time.Second)
	ctx = metadata.AppendToOutgoingContext(ctx, "servicefilter-app-id", servicefilter_app_id)
	defer cancel()
	bidiStream, err := c.BidiStream(ctx)
	if err != nil {
		log.Fatal(err)
	}

	waitc := make(chan struct{})
	go func() {
		defer close(waitc)
		for {
			msg, err := bidiStream.Recv()
			if err == io.EOF {
				return
			}
			if err != nil {
				log.Printf("Recv error: %v", err)
				return
			}
			log.Printf("[bidi client receive] %s", msg.GetMessage())
		}
	}()

	messages := []string{"Hello", "How are you?", "Bye"}
	for _, text := range messages {
		if err := bidiStream.Send(&pb.HelloRequest{Name: text}); err != nil {
			log.Fatal(err)
		}
		time.Sleep(1 * time.Second)
	}

	bidiStream.CloseSend()

	<-waitc
	log.Println("Chat finished")

}
