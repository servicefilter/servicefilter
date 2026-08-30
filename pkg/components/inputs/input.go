package inputs

import (
	"context"
	"io"

	"github.com/servicefilter/servicefilter-go/pkg/components/interceptors"
)

type ServicefilterInput interface {
	Init(ctx context.Context, metadata Metadata, streamHandler interceptors.ServicefilterStreamHandler) error
	// Read(ctx context.Context, handler Handler) error
	io.Closer
}

// type Handler func(context.Context, *ReadResponse) ([]byte, error)
