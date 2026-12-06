#!/usr/bin/env bash
# 从华为云 SWR 镜像下载已同步的 GitHub Release 附件，用法与直接下载 GitHub 地址一样：
#
#   file-pull.sh https://github.com/derailed/k9s/releases/download/v0.32.5/k9s_Linux_amd64.tar.gz [保存路径]
#
# 文件需先同步（提 Sync File issue，标题写下载地址）。环境变量 MIRROR 默认 swr.cn-east-3.myhuaweicloud.com/sreyun（内网 HTTP 仓库写 http://…）；LAYOUT=flat 表示仓库名压平成一级。
# URL → 仓库/标签的映射必须与 .github/scripts/sync-file.sh 的 map_url 保持一致。
set -euo pipefail

MIRROR=${MIRROR:-swr.cn-east-3.myhuaweicloud.com/sreyun}
URL_RE='^https://github\.com/([A-Za-z0-9][A-Za-z0-9-]{0,38})/([A-Za-z0-9][A-Za-z0-9._-]{0,99})/releases/download/([A-Za-z0-9._+%-]{1,128})/([A-Za-z0-9._+%-]{1,200})$'

die() { echo "错误：$*" >&2; exit 1; }
[ $# -ge 1 ] || die "用法：$0 <GitHub Release 下载地址> [保存路径]"
command -v curl >/dev/null || die "需要 curl"
if command -v sha256sum >/dev/null; then sha() { sha256sum "$@" | cut -c1-64; }; else sha() { shasum -a 256 "$@" | cut -c1-64; }; fi

u=$(printf '%s' "$1" | tr -d '[:space:]')
case $u in github.com/*) u="https://$u" ;; http://github.com/*) u="https://${u#http://}" ;; esac
u=${u%%[?#]*}
[[ $u =~ $URL_RE ]] || die "只支持 GitHub Release 附件地址：https://github.com/<用户>/<仓库>/releases/download/<标签>/<文件名>"
owner=${BASH_REMATCH[1]} repo=${BASH_REMATCH[2]} tag=${BASH_REMATCH[3]} file=${BASH_REMATCH[4]}
path="files/github.com/$(printf '%s/%s' "$owner" "$repo" | tr 'A-Z' 'a-z')"
t=$(printf '%s__%s' "$tag" "$file" | sed -E 's/[^A-Za-z0-9_.-]/-/g; s/^[.-]/_/')
if [ "${#t}" -gt 128 ]; then t="${t:0:110}-$(printf '%s' "$u" | sha | cut -c1-16)"; fi
out=${2:-$file}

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
full="${MIRROR#*/}/$(flat "$path")"
accept='application/vnd.oci.image.manifest.v1+json'

# 标准 Bearer challenge：按 WWW-Authenticate 匿名换 token（华为云 SWR、Harbor、阿里云 ACR 等）；无需认证的仓库不带 token
auth=()
challenge=$(curl -sS -o /dev/null -D - -H "Accept: $accept" "$base/v2/$full/manifests/$t" | tr -d '\r' | grep -i '^www-authenticate: *bearer' || true)
if [ -n "$challenge" ]; then
  realm=$(printf '%s' "$challenge" | sed -nE 's/.*realm="([^"]+)".*/\1/p')
  service=$(printf '%s' "$challenge" | sed -nE 's/.*service="([^"]*)".*/\1/p')
  sep='?'; case $realm in *'?'*) sep='&' ;; esac
  token=$(curl -fsS "$realm${sep}service=$service&scope=repository:$full:pull" | sed -nE 's/.*"(access_)?token" *: *"([^"]+)".*/\2/p' | head -1) || true
  [ -n "$token" ] || die "镜像仓库里还没有这个文件（或获取匿名 token 失败）"
  auth=(-H "Authorization: Bearer $token")
fi

manifest=$(curl -fsS ${auth[@]+"${auth[@]}"} -H "Accept: $accept" \
  "$base/v2/$full/manifests/$t") ||
  die "镜像仓库里还没有这个文件。请先提交同步：https://github.com/sreyun/docker-registry-mirrors/issues/new?template=sync-file.yml （标题写 $u）"

# 文件层是 layers 里唯一的 application/octet-stream；config 是空对象
digest=$(printf '%s' "$manifest" | tr -d '\n ' | grep -oE '"mediaType":"application/octet-stream","digest":"sha256:[a-f0-9]{64}"' |
  grep -oE '[a-f0-9]{64}' | head -1)
[ -n "$digest" ] || die "无法解析文件清单"

echo "下载 $file → $out"
curl -fL -# --retry 3 -C - ${auth[@]+"${auth[@]}"} -o "$out.partial" "$base/v2/$full/blobs/sha256:$digest"
[ "$(sha "$out.partial")" = "$digest" ] || { rm -f "$out.partial"; die "sha256 校验失败"; }
mv "$out.partial" "$out"
echo "完成：$out（sha256 $digest）"
