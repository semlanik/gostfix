export GOPATH=${PWD}/go
export GOBIN=$(go env GOPATH)/bin
export PATH=$PATH:$GOBIN

go install google.golang.org/protobuf/cmd/protoc-gen-go@latest
go install google.golang.org/grpc/cmd/protoc-gen-go-grpc@latest

RPC_PATH=common
rm -f $RPC_PATH/*.pb.go
protoc --go_out=. --go-grpc_out=. $RPC_PATH/gostfix.proto -I$RPC_PATH

RPC_PATH=service
rm -f $RPC_PATH/*.pb.go
protoc --go_out=. --go-grpc_out=. $RPC_PATH/service.proto -I$RPC_PATH

go get || exit 1
go build -o bin/gostfix || exit 1
go mod tidy || exit 1

# go env
# go install google.golang.org/protobuf/compiler/protogen
# go install github.com/amsokol/protoc-gen-gotag
#
# # mkdir -p $RPC_PATH
# export RPC_PATH=common
# rm -f $RPC_PATH/*.pb.go
# protoc -I$RPC_PATH --go_out=plugins=grpc:$PWD $RPC_PATH/gostfix.proto
# protoc -I$RPC_PATH --gotag_out=xxx="bson+\"-\"",output_path=$RPC_PATH:. $RPC_PATH/gostfix.proto
#
# export RPC_PATH=service
# rm -f $RPC_PATH/*.pb.go
# protoc -I$RPC_PATH --go_out=plugins=grpc:$PWD $RPC_PATH/service.proto
# protoc -I$RPC_PATH --gotag_out=xxx="bson+\"-\"",output_path=$RPC_PATH:. $RPC_PATH/service.proto

#echo "Installing data"
#rm -rf data
#mkdir data
#cp -a main.ini data/
#cp -a main.cf data/
#cp -a vmailbox.db data/
# cp -a web/assets data/
# cp -a web/css data/
# cp -a web/js data/
# cp -a web/templates data/
#
# go build -o bin/gostfix
# go mod tidy
