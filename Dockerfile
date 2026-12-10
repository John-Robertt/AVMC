# syntax=docker/dockerfile:1

FROM golang:1.22-alpine AS build

WORKDIR /src

# 先下载模块依赖，源码变更时不重复拉取依赖层。
COPY go.mod go.sum ./
RUN go mod download

# 仅复制编译所需的源码目录，避免文档或本地配置文件破坏构建缓存或进入镜像构建层。
COPY cmd ./cmd
COPY internal ./internal

# buildx 自动注入 TARGETOS 与 TARGETARCH，支持 linux/amd64 与 linux/arm64 多架构静态编译。
ARG TARGETOS
ARG TARGETARCH

RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
  go build -trimpath -ldflags "-s -w" -o /out/avmc ./cmd/avmc

FROM alpine:3.19
RUN apk add --no-cache ca-certificates
COPY --from=build /out/avmc /usr/local/bin/avmc

ENTRYPOINT ["avmc"]
CMD ["--help"]
