// Package proto содержит protobuf-сообщения и gRPC-контракт сервиса Metrics.
//
// Для генерации нужны protoc 33.2, protoc-gen-go v1.36.12 и protoc-gen-go-grpc v1.6.2
// в PATH. Сгенерированные файлы хранятся в репозитории; обычная сборка не требует protoc.
package proto

//go:generate protoc --go_out=. --go_opt=paths=source_relative --go-grpc_out=. --go-grpc_opt=paths=source_relative metrics.proto
