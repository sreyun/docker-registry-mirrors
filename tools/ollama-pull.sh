#!/usr/bin/env bash
# 从华为云 SWR 镜像下载 Ollama 模型，放进本机 Ollama 模型目录，之后照常 `ollama run <模型>`。
#
# 用法：ollama-pull.sh <模型[:标签]> [模型目录]
#   ollama-pull.sh qwen3:0.6b
#   ollama-pull.sh library/qwen3:0.6b /usr/share/ollama/.ollama/models
#
# 模型需先同步到镜像仓库（提 Sync Image issue，标题写 registry.ollama.ai/library/qwen3:0.6b）。
# 为什么不能直接 `ollama pull swr...`：Ollama 客户端用自己的签名去换 token，SWR 不认，会返回 401。
# 环境变量：MIRROR（默认 swr.cn-east-3.myhuaweicloud.com/sreyun，内网 HTTP 仓库写 http://…）、LAYOUT（flat：仓库名压平）、OLLAMA_MODELS（模型目录）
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

# MIRROR 可写成 http://<地址>/<命名空间>：内网未启用 TLS 的仓库（私有化部署自带的 registry:2）
scheme=https; case $MIRROR in http://*) scheme=http ;; esac
MIRROR=${MIRROR#http://}; MIRROR=${MIRROR#https://}
registry=${MIRROR%%/*}
base="$scheme://$registry"
# LAYOUT=flat：镜像仓库把多级路径压平成一级（阿里云 / 腾讯云个人版），规则与 swr-mirror 相同
flat() {
  [ "${LAYOUT:-nested}" = flat ] || { printf '%s' "$1"; return; }
  local r
  r=$(printf '%s' "$1" | tr '/:' '__')
  # 原路径含 _、名字恰好以「-16 位十六进制」结尾或超过 64 个字符时加哈希，保证不同路径不撞名
  if [ "${#r}" -gt 64 ] || [[ $1 == *_* ]] || [[ $r =~ -[0-9a-f]{16}$ ]]; then
    r="${r:0:47}-$(printf '%s' "$1" | { sha256sum 2>/dev/null || shasum -a 256; } | cut -c1-16)"
  fi
  printf '%s' "$r"
}
repo="${MIRROR#*/}/$(flat "$SRC_HOST/$name")"
accept='application/vnd.docker.distribution.manifest.v2+json'

# 标准 Bearer challenge：按 WWW-Authenticate 匿名换 token（华为云 SWR、Harbor、阿里云 ACR 等）；无需认证的仓库不带 token
auth=()
challenge=$(curl -sS -o /dev/null -D - -H "Accept: $accept" "$base/v2/$repo/manifests/$tag" | tr -d '\r' | grep -i '^www-authenticate: *bearer' || true)
if [ -n "$challenge" ]; then
  realm=$(printf '%s' "$challenge" | sed -nE 's/.*realm="([^"]+)".*/\1/p')
  service=$(printf '%s' "$challenge" | sed -nE 's/.*service="([^"]*)".*/\1/p')
  sep='?'; case $realm in *'?'*) sep='&' ;; esac
  token=$(curl -fsS "$realm${sep}service=$service&scope=repository:$repo:pull" | sed -nE 's/.*"(access_)?token" *: *"([^"]+)".*/\2/p' | head -1) || true
  [ -n "$token" ] || die "镜像仓库里没有 $name:$tag（或获取匿名 token 失败）"
  auth=(-H "Authorization: Bearer $token")
fi

manifest=$(curl -fsS ${auth[@]+"${auth[@]}"} -H "Accept: $accept" \
  "$base/v2/$repo/manifests/$tag") ||
  die "镜像仓库里没有 $name:$tag。请先提交同步：https://github.com/sreyun/docker-registry-mirrors/issues/new?template=sync-image.yml （标题写 $SRC_HOST/$name:$tag）"

# 提取 config 与各层的 digest（不依赖 jq）
digests=$(printf '%s' "$manifest" | grep -oE '"digest" *: *"sha256:[a-f0-9]{64}"' | grep -oE '[a-f0-9]{64}' | awk '!seen[$0]++')
[ -n "$digests" ] || die "无法解析模型清单"

echo "下载 $name:$tag → $dir"
for d in $digests; do
  f="$dir/blobs/sha256-$d"
  if [ -f "$f" ] && [ "$(sha "$f")" = "$d" ]; then echo "  已存在 ${d:0:12}"; continue; fi
  echo "  下载 ${d:0:12}"
  curl -fL -# --retry 3 -C - ${auth[@]+"${auth[@]}"} -o "$f.partial" "$base/v2/$repo/blobs/sha256:$d"
  [ "$(sha "$f.partial")" = "$d" ] || { rm -f "$f.partial"; die "校验失败：${d:0:12}"; }
  mv "$f.partial" "$f"
done
printf '%s' "$manifest" > "$dir/manifests/$SRC_HOST/$name/$tag"

short=${name#library/}
echo "完成。运行：ollama run $short:$tag"
