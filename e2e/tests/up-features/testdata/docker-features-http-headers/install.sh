#!/usr/bin/env bash

set -e

export DEBIAN_FRONTEND=noninteractive

apt_opts=(-o Acquire::Retries=1 -o Acquire::http::Timeout=10 -o Acquire::https::Timeout=10)
apt-get "${apt_opts[@]}" update
apt-get "${apt_opts[@]}" install -y hello
