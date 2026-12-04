# syntax=docker/dockerfile:1
ARG GO_IMAGE=golang:1.25.5
ARG PYTHON_IMAGE=python:3.12.13-slim-bookworm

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

FROM ${PYTHON_IMAGE} AS runtime
RUN --mount=type=cache,id=sk-bookworm-apt,target=/var/cache/apt,sharing=locked \
    --mount=type=cache,id=sk-bookworm-lists,target=/var/lib/apt/lists,sharing=locked \
    rm -f /etc/apt/apt.conf.d/docker-clean \
    && apt-get -o Acquire::Retries=4 update \
    && apt-get -o Acquire::Retries=4 install -y --no-install-recommends ca-certificates fonts-noto-cjk libreoffice-writer \
    && groupadd --gid 10001 superknowledge \
    && useradd --uid 10001 --gid superknowledge --create-home superknowledge

WORKDIR /app
# 解析和转换都以 Python 子进程的方式在本镜像里运行：没有配置 services.docreader.url 和
# services.converter.url 时，Go 服务回退为临时启动 python -m docreader / python -m converter。
COPY docreader/requirements.txt /tmp/docreader-requirements.txt
COPY converter/requirements.txt /tmp/converter-requirements.txt
RUN pip install --disable-pip-version-check --no-cache-dir \
    -r /tmp/docreader-requirements.txt -r /tmp/converter-requirements.txt \
    && rm -f /tmp/docreader-requirements.txt /tmp/converter-requirements.txt
COPY --from=build /out/super-knowledge /usr/local/bin/super-knowledge
# 两个 Python 包共用的 HTTP 底座，以及 docreader、converter 本身。
COPY servicekit ./servicekit
COPY docreader ./docreader
COPY converter ./converter
COPY config/application.yaml ./config/application.yaml
COPY testdata/knowledge ./testdata/knowledge

# 子进程回退方式用到的解释器和包目录；LibreOffice 由 converter 在 PATH 上自行查找。
ENV PYTHONDONTWRITEBYTECODE=1 \
    PYTHONUNBUFFERED=1 \
    HOME=/home/superknowledge \
    SK_DOCREADER_DIR=/app \
    SK_DOCREADER_PYTHON=/usr/local/bin/python
USER 10001:10001
EXPOSE 8090
ENTRYPOINT ["super-knowledge"]
CMD ["serve"]
