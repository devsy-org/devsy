FROM ghcr.io/devsy-org/test-images/base:ubuntu

RUN apt_opts='-o Acquire::Retries=1 -o Acquire::http::Timeout=10 -o Acquire::https::Timeout=10' \
    && DEBIAN_FRONTEND=noninteractive apt-get $apt_opts update \
    && DEBIAN_FRONTEND=noninteractive apt-get $apt_opts install -y \
    curl apache2 git openssh-server \
    && rm -rf /var/lib/apt/lists/*

RUN chown -R www-data /var/www

RUN chsh -s /bin/bash www-data

CMD ["tail", "-f", "/dev/null"]
