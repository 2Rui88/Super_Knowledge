# syntax=docker/dockerfile:1
ARG GO_IMAGE=golang:1.25.5
ARG PYTHON_IMAGE=python:3.12.13-slim-bookworm

FROM ${GO_IMAGE} AS build
WORKDIR /src
COPY go.mod go.sum ./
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
COPY docreader/requirements.txt /tmp/docreader-requirements.txt
RUN pip install --disable-pip-version-check --no-cache-dir -r /tmp/docreader-requirements.txt \
    && rm -f /tmp/docreader-requirements.txt
COPY --from=build /out/super-knowledge /usr/local/bin/super-knowledge
COPY docreader ./docreader
COPY config/application.yaml ./config/application.yaml
COPY testdata/knowledge ./testdata/knowledge

ENV PYTHONDONTWRITEBYTECODE=1 \
    PYTHONUNBUFFERED=1 \
    HOME=/home/superknowledge \
    SK_DOCREADER_DIR=/app \
    SK_DOCREADER_PYTHON=/usr/local/bin/python \
    SK_DOCREADER_SOFFICE=/usr/bin/soffice
USER 10001:10001
EXPOSE 8090
ENTRYPOINT ["super-knowledge"]
CMD ["serve"]
