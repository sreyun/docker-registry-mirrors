#!/usr/bin/env bash
# 安装 skopeo 与华为云 CLI（hcloud），供同步、索引工作流共用
set -euo pipefail
if ! command -v skopeo >/dev/null; then
  sudo apt-get update -qq
  sudo apt-get install -y -qq skopeo
fi
if ! command -v hcloud >/dev/null; then
  curl -fsSL --retry 3 -o /tmp/hcloud.tar.gz https://cn-north-4-hdn-koocli.obs.cn-north-4.myhuaweicloud.com/cli/latest/huaweicloud-cli-linux-amd64.tar.gz
  sudo tar xf /tmp/hcloud.tar.gz -C /usr/local/bin hcloud --no-same-owner
  sudo chmod 0755 /usr/local/bin/hcloud # 包内权限只给 root，普通用户无法执行
  rm -f /tmp/hcloud.tar.gz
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
hcloud version 2>/dev/null | head -1 || true
