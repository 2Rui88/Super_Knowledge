# syntax=docker/dockerfile:1
ARG PYTHON_IMAGE=python:3.12.13-slim-bookworm
FROM ${PYTHON_IMAGE}
RUN --mount=type=cache,id=sk-bookworm-apt,target=/var/cache/apt,sharing=locked \
    --mount=type=cache,id=sk-bookworm-lists,target=/var/lib/apt/lists,sharing=locked \
    rm -f /etc/apt/apt.conf.d/docker-clean \
    && apt-get -o Acquire::Retries=4 update \
    && apt-get -o Acquire::Retries=4 install -y --no-install-recommends emf2svg librsvg2-bin libwmf-bin fonts-noto-cjk fonts-urw-base35
RUN groupadd --gid 10001 service && useradd --uid 10001 --gid service --create-home service
WORKDIR /app
ENV PYTHONDONTWRITEBYTECODE=1 PYTHONUNBUFFERED=1 HOME=/home/service
COPY docreader/requirements.txt /tmp/requirements.txt
RUN pip install --disable-pip-version-check --no-cache-dir -r /tmp/requirements.txt && rm /tmp/requirements.txt
COPY servicekit ./servicekit
COPY docreader ./docreader
USER 10001:10001
EXPOSE 8091
HEALTHCHECK --interval=5s --timeout=3s --retries=12 CMD python -c "from urllib.request import urlopen; urlopen('http://127.0.0.1:8091/healthz', timeout=2).close()"
CMD ["python", "-m", "docreader.server"]
