# syntax=docker/dockerfile:1
ARG GO_IMAGE=golang:1.25.5


FROM ${GO_IMAGE} AS build
WORKDIR /src
COPY go.mod go.sum ./
# 构建时下载 Go 模块所用的代理。默认与 Go 官方一致，网络受限时通过构建参数覆盖。
ARG GOPROXY=https://proxy.golang.org,direct
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY cmd ./cmd
COPY config ./config
COPY internal ./internal
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 go build -trimpath -o /out/super-knowledge ./cmd/super-knowledge

FROM debian:bookworm-slim AS runtime
RUN apt-get -o Acquire::Retries=4 update \
    && apt-get -o Acquire::Retries=4 install -y --no-install-recommends ca-certificates \
    && rm -rf /var/lib/apt/lists/*
WORKDIR /app
COPY --from=build /out/super-knowledge /usr/local/bin/super-knowledge
COPY config/application.yaml ./config/application.yaml
COPY testdata/knowledge ./testdata/knowledge
USER 10001:10001
EXPOSE 8090
ENTRYPOINT ["super-knowledge"]
CMD ["serve"]