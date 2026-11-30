FROM ghcr.io/devsy-org/test-images/base:ubuntu AS base

RUN apt_opts='-o Acquire::Retries=1 -o Acquire::http::Timeout=10 -o Acquire::https::Timeout=10' \
    && apt-get $apt_opts update \
    && apt-get $apt_opts install -y vim

FROM base

RUN mkdir -p /app
WORKDIR /app
