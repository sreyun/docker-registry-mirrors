#!/usr/bin/env bash
# 安装 swr-mirror（Linux / macOS）。优先从国内镜像仓库下载，失败时改从 GitHub Release 下载，并校验 sha256。
#
#   curl -fsSL https://cdn.jsdelivr.net/gh/sreyun/docker-registry-mirrors@main/tools/install.sh | bash
#
# 环境变量：
#   VERSION       安装指定版本，如 1.1.0（默认最新版）
#   INSTALL_DIR   安装目录（默认 /usr/local/bin，不可写时自动使用 sudo）
#   SWR_MIRROR    镜像仓库 <域名>/<命名空间>（默认 swr.cn-east-3.myhuaweicloud.com/sreyun）
set -euo pipefail

REPO=${SWR_MIRROR_REPO:-sreyun/docker-registry-mirrors}
MIRROR=${SWR_MIRROR:-swr.cn-east-3.myhuaweicloud.com/sreyun}
[ "$MIRROR" = huawei ] && MIRROR=swr.cn-east-3.myhuaweicloud.com/sreyun
INSTALL_DIR=${INSTALL_DIR:-/usr/local/bin}

die() { echo "错误：$*" >&2; exit 1; }
info() { echo "==> $*" >&2; }
command -v curl >/dev/null || die "需要 curl"
command -v tar >/dev/null || die "需要 tar"
if command -v sha256sum >/dev/null; then sha() { sha256sum "$1" | cut -c1-64; }; else sha() { shasum -a 256 "$1" | cut -c1-64; }; fi

case $(uname -s) in Linux) os=linux ;; Darwin) os=darwin ;; *) die "不支持的系统：$(uname -s)（Windows 请用 install.ps1）" ;; esac
case $(uname -m) in x86_64 | amd64) arch=amd64 ;; aarch64 | arm64) arch=arm64 ;; *) die "不支持的架构：$(uname -m)" ;; esac

version=${VERSION:-}
version=${version#v}
if [ -z "$version" ]; then
  # jsDelivr 国内一般可访问；失败时用 GitHub API
  version=$(curl -fsS --max-time 15 "https://data.jsdelivr.com/v1/packages/gh/$REPO/resolved?specifier=latest" 2>/dev/null |
    sed -nE 's/.*"version":"([^"]+)".*/\1/p') || true
  [ -n "$version" ] || version=$(curl -fsS --max-time 15 "https://api.github.com/repos/$REPO/releases/latest" |
    sed -nE 's/.*"tag_name": *"v?([^"]+)".*/\1/p' | head -1) || true
  [ -n "$version" ] || die "无法获取最新版本号，可以用 VERSION=x.y.z 指定"
fi
[[ $version =~ ^[0-9]+\.[0-9]+\.[0-9]+([.-][A-Za-z0-9.]+)?$ ]] || die "版本号不合法：$version"

registry=${MIRROR%%/*}
repo_path="${MIRROR#*/}/files/github.com/$(printf '%s' "$REPO" | tr 'A-Z' 'a-z')"
token=""

# 从镜像仓库下载 Release 附件：按标准 Registry 流程匿名换 token → 读清单 → 下载文件层
mirror_get() { # $1 文件名 $2 保存路径
  local tag="v${version}__$1" hdr realm service manifest digest
  if [ -z "$token" ]; then
    hdr=$(curl -sI --max-time 15 "https://$registry/v2/$repo_path/manifests/$tag" | tr -d '\r' | grep -i '^www-authenticate:' || true)
    realm=$(printf '%s' "$hdr" | sed -nE 's/.*realm="([^"]+)".*/\1/p')
    service=$(printf '%s' "$hdr" | sed -nE 's/.*service="([^"]+)".*/\1/p')
    [ -n "$realm" ] || return 1
    token=$(curl -fsS --max-time 15 "$realm?service=$service&scope=repository:$repo_path:pull" |
      sed -nE 's/.*"(access_token|token)":"([^"]+)".*/\2/p') || return 1
    [ -n "$token" ] || return 1
  fi
  manifest=$(curl -fsS --max-time 15 -H "Authorization: Bearer $token" -H 'Accept: application/vnd.oci.image.manifest.v1+json' \
    "https://$registry/v2/$repo_path/manifests/$tag") || return 1
  digest=$(printf '%s' "$manifest" | tr -d '\n ' | grep -oE '"mediaType":"application/octet-stream","digest":"sha256:[a-f0-9]{64}"' |
    grep -oE '[a-f0-9]{64}' | head -1)
  [ -n "$digest" ] || return 1
  curl -fsSL --retry 3 -H "Authorization: Bearer $token" -o "$2" "https://$registry/v2/$repo_path/blobs/sha256:$digest" || return 1
  [ "$(sha "$2")" = "$digest" ]
}

fetch() { # $1 文件名 $2 保存路径
  if mirror_get "$1" "$2"; then return 0; fi
  info "国内镜像仓库没有 $1，改从 GitHub 下载"
  curl -fL --retry 3 -# -o "$2" "https://github.com/$REPO/releases/download/v$version/$1"
}

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
archive="swr-mirror_${version}_${os}_${arch}.tar.gz"
info "下载 swr-mirror $version（$os/$arch）"
fetch checksums.txt "$tmp/checksums.txt"
fetch "$archive" "$tmp/$archive"
want=$(awk -v f="$archive" '$2==f {print $1}' "$tmp/checksums.txt")
[ -n "$want" ] && [ "$(sha "$tmp/$archive")" = "$want" ] || die "sha256 校验失败：$archive"
tar -xzf "$tmp/$archive" -C "$tmp" swr-mirror

if [ -w "$INSTALL_DIR" ] || { [ ! -e "$INSTALL_DIR" ] && mkdir -p "$INSTALL_DIR" 2>/dev/null; }; then
  install -m 0755 "$tmp/swr-mirror" "$INSTALL_DIR/swr-mirror"
elif command -v sudo >/dev/null; then
  info "需要管理员权限写入 $INSTALL_DIR"
  sudo install -m 0755 "$tmp/swr-mirror" "$INSTALL_DIR/swr-mirror"
else
  die "$INSTALL_DIR 不可写，可以用 INSTALL_DIR=\$HOME/.local/bin 安装到用户目录"
fi
info "已安装到 $INSTALL_DIR/swr-mirror"
"$INSTALL_DIR/swr-mirror" version
case :$PATH: in *:"$INSTALL_DIR":*) ;; *) info "提示：$INSTALL_DIR 不在 PATH 中，请把它加入 PATH" ;; esac
