#!/usr/bin/env bash
# 从华为云 SWR 镜像下载 Ollama 模型，放进本机 Ollama 模型目录，之后照常 `ollama run <模型>`。
#
# 用法：ollama-pull.sh <模型[:标签]> [模型目录]
#   ollama-pull.sh qwen3:0.6b
#   ollama-pull.sh library/qwen3:0.6b /usr/share/ollama/.ollama/models
#
# 模型需先同步到镜像仓库（提 Sync Image issue，标题写 registry.ollama.ai/library/qwen3:0.6b）。
# 为什么不能直接 `ollama pull swr...`：Ollama 客户端用自己的签名去换 token，SWR 不认，会返回 401。
# 环境变量：MIRROR（默认 swr.cn-east-3.myhuaweicloud.com/sreyun）、OLLAMA_MODELS（模型目录）
set -euo pipefail

MIRROR=${MIRROR:-swr.cn-east-3.myhuaweicloud.com/sreyun}
SRC_HOST=registry.ollama.ai

die() { echo "错误：$*" >&2; exit 1; }
[ $# -ge 1 ] || die "用法：$0 <模型[:标签]> [模型目录]"
command -v curl >/dev/null || die "需要 curl"

# 规范化模型名：qwen3 → library/qwen3:latest；去掉可选的 registry.ollama.ai/ 前缀
name=${1#"$SRC_HOST"/}
case $name in */*) ;; *) name="library/$name" ;; esac
case ${name##*/} in *:*) tag=${name##*:}; name=${name%:*} ;; *) tag=latest ;; esac
[[ $name =~ ^[a-z0-9][a-z0-9._-]*/[a-z0-9][a-z0-9._-]*$ && $tag =~ ^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$ ]] || die "模型名不合法：$1"

# 模型目录：参数 > OLLAMA_MODELS > Linux 服务默认目录（可写时）> ~/.ollama/models
dir=${2:-${OLLAMA_MODELS:-}}
if [ -z "$dir" ]; then
  if [ -w /usr/share/ollama/.ollama/models ]; then dir=/usr/share/ollama/.ollama/models; else dir="$HOME/.ollama/models"; fi
fi
mkdir -p "$dir/blobs" "$dir/manifests/$SRC_HOST/$name"

if command -v sha256sum >/dev/null; then sha() { sha256sum "$1" | cut -c1-64; }; else sha() { shasum -a 256 "$1" | cut -c1-64; }; fi

registry=${MIRROR%%/*}
repo="${MIRROR#*/}/$SRC_HOST/$name"
token=$(curl -fsS "https://$registry/swr/auth/v2/registry/auth/?service=$registry&scope=repository:$repo:pull" |
  sed -nE 's/.*"token":"([^"]+)".*/\1/p') || true
[ -n "$token" ] || die "获取匿名 token 失败"
auth=(-H "Authorization: Bearer $token")

manifest=$(curl -fsS "${auth[@]}" -H 'Accept: application/vnd.docker.distribution.manifest.v2+json' \
  "https://$registry/v2/$repo/manifests/$tag") ||
  die "镜像仓库里没有 $name:$tag。请先提交同步：https://github.com/sreyun/docker-registry-mirrors/issues/new?template=sync-image.yml （标题写 $SRC_HOST/$name:$tag）"

# 提取 config 与各层的 digest（不依赖 jq）
digests=$(printf '%s' "$manifest" | grep -oE '"digest" *: *"sha256:[a-f0-9]{64}"' | grep -oE '[a-f0-9]{64}' | awk '!seen[$0]++')
[ -n "$digests" ] || die "无法解析模型清单"

echo "下载 $name:$tag → $dir"
for d in $digests; do
  f="$dir/blobs/sha256-$d"
  if [ -f "$f" ] && [ "$(sha "$f")" = "$d" ]; then echo "  已存在 ${d:0:12}"; continue; fi
  echo "  下载 ${d:0:12}"
  curl -fL -# --retry 3 -C - "${auth[@]}" -o "$f.partial" "https://$registry/v2/$repo/blobs/sha256:$d"
  [ "$(sha "$f.partial")" = "$d" ] || { rm -f "$f.partial"; die "校验失败：${d:0:12}"; }
  mv "$f.partial" "$f"
done
printf '%s' "$manifest" > "$dir/manifests/$SRC_HOST/$name/$tag"

short=${name#library/}
echo "完成。运行：ollama run $short:$tag"
