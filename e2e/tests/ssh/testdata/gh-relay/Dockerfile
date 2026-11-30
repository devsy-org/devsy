FROM ghcr.io/devsy-org/test-images/base:ubuntu
USER root
RUN apt_opts='-o Acquire::Retries=1 -o Acquire::http::Timeout=10 -o Acquire::https::Timeout=10' \
    && apt-get $apt_opts update \
    && apt-get $apt_opts install -y --no-install-recommends dbus gnome-keyring ca-certificates \
    && rm -rf /var/lib/apt/lists/*
COPY gh /opt/fixture-gh
COPY ghfixture /opt/ghfixture
RUN install -m 755 /opt/fixture-gh /usr/bin/gh && install -m 755 /opt/fixture-gh /usr/local/bin/gh
USER vscode
