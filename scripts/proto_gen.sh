protoc \
  --proto_path=./examples/helloworld/helloworld \
  --go_out=./examples/helloworld/helloworld \
  --go_opt=paths=source_relative \
  --go-grpc_out=./examples/helloworld/helloworld \
  --go-grpc_opt=paths=source_relative \
  helloworld.proto

protoc \
  --proto_path=./internal/plugins/echo \
  --go_out=./internal/plugins/echo \
  --go_opt=paths=source_relative \
  --go-grpc_out=./internal/plugins/echo \
  --go-grpc_opt=paths=source_relative \
  echo.proto