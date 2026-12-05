#!/usr/bin/env bash
# 安装 skopeo 与 oras（oras 校验 sha256），供同步工作流使用。
# SWR 管理接口（设为公开、列出仓库）由 swr-mirror 直接调用，不再需要华为云 CLI。
set -euo pipefail
if ! command -v skopeo >/dev/null; then
  sudo apt-get update -qq
  sudo apt-get install -y -qq skopeo
fi
if ! command -v oras >/dev/null; then # 复制 Ollama 模型、推送文件制品用
  ORAS_VERSION=1.4.0
  base="https://github.com/oras-project/oras/releases/download/v${ORAS_VERSION}"
  tgz="oras_${ORAS_VERSION}_linux_amd64.tar.gz"
  curl -fsSL --retry 3 -o "/tmp/$tgz" "$base/$tgz"
  curl -fsSL --retry 3 "$base/oras_${ORAS_VERSION}_checksums.txt" | grep " $tgz\$" | (cd /tmp && sha256sum -c -)
  sudo tar xzf "/tmp/$tgz" -C /usr/local/bin oras --no-same-owner
  rm -f "/tmp/$tgz"
fi
skopeo --version
oras version | head -1
