package commons

import "fmt"

// ByteCodec here is still sending proto messages. It's just they are
// in []byte form.
type ByteCodec struct{}

func (c *ByteCodec) Marshal(v any) ([]byte, error) {
	if b, ok := v.([]byte); ok {
		return b, nil
	}
	return nil, fmt.Errorf("grpctransport: message is %T, but must be a []byte", v)
}

func (c *ByteCodec) Unmarshal(data []byte, v any) error {
	if b, ok := v.(*[]byte); ok {
		*b = data
		return nil
	}
	return fmt.Errorf("grpctransport: target is %T, but must be *[]byte", v)
}

func (c *ByteCodec) Name() string {
	// Return "" to ensure the Content-Type header is "application/grpc",
	// which is expected by standard gRPC servers for protobuf messages.
	return ""
}
