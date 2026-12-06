#!/usr/bin/env bash
# 从华为云 SWR 镜像下载已同步的 HuggingFace 模型，还原成模型目录，之后可直接 `vllm serve <目录>`。
#
# 用法：hf-pull.sh <组织/模型[@分支或提交]> [保存目录]
#   hf-pull.sh Qwen/Qwen3-0.6B                 # 下载到 ./Qwen3-0.6B
#   hf-pull.sh Qwen/Qwen3-0.6B /data/models/qwen3-0.6b
#
# 模型需先同步（提 Sync Model issue，标题写 huggingface.co/<组织>/<模型>）。
# 支持断点续传；已下载且 sha256 正确的文件会跳过。需要 curl 与 python3（或 python）。
# 环境变量 MIRROR 默认 swr.cn-east-3.myhuaweicloud.com/sreyun（内网 HTTP 仓库写 http://…）；LAYOUT=flat 表示仓库名压平成一级。
set -euo pipefail

MIRROR=${MIRROR:-swr.cn-east-3.myhuaweicloud.com/sreyun}
NAME_RE='^[A-Za-z0-9][A-Za-z0-9._-]{0,95}/[A-Za-z0-9][A-Za-z0-9._-]{0,95}$'
REV_RE='^[A-Za-z0-9_][A-Za-z0-9._-]{0,99}$'

die() { echo "错误：$*" >&2; exit 1; }
[ $# -ge 1 ] || die "用法：$0 <组织/模型[@分支或提交]> [保存目录]"
command -v curl >/dev/null || die "需要 curl"
PY=$(command -v python3 || command -v python || true) # Windows Git Bash 下通常只有 python
[ -n "$PY" ] || die "需要 python3"
if command -v sha256sum >/dev/null; then sha() { sha256sum "$1" | cut -c1-64; }; else sha() { shasum -a 256 "$1" | cut -c1-64; }; fi

s=$(printf '%s' "$1" | tr -d '[:space:]')
s=${s#http://}; s=${s#https://}; s=${s#www.}
case $s in huggingface.co/* | hf.co/*) s=${s#*/} ;; esac
s=${s%/}
rev=main
case $s in */tree/*) rev=${s#*/tree/}; s=${s%%/tree/*} ;; esac
case $s in *@*) rev=${s#*@}; s=${s%%@*} ;; esac
[[ $s =~ $NAME_RE && $rev =~ $REV_RE && $s != *..* ]] || die "模型名不合法：$1（格式：组织/模型，例如 Qwen/Qwen3-0.6B）"
dir=${2:-./${s#*/}}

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
repo="${MIRROR#*/}/$(flat "models/huggingface.co/$(printf '%s' "$s" | tr 'A-Z' 'a-z')")"
accept='application/vnd.oci.image.manifest.v1+json'

# 标准 Bearer challenge：按 WWW-Authenticate 匿名换 token（华为云 SWR、Harbor、阿里云 ACR 等）；无需认证的仓库不带 token
auth=()
challenge=$(curl -sS -o /dev/null -D - -H "Accept: $accept" "$base/v2/$repo/manifests/$rev" | tr -d '\r' | grep -i '^www-authenticate: *bearer' || true)
if [ -n "$challenge" ]; then
  realm=$(printf '%s' "$challenge" | sed -nE 's/.*realm="([^"]+)".*/\1/p')
  service=$(printf '%s' "$challenge" | sed -nE 's/.*service="([^"]*)".*/\1/p')
  sep='?'; case $realm in *'?'*) sep='&' ;; esac
  token=$(curl -fsS "$realm${sep}service=$service&scope=repository:$repo:pull" | sed -nE 's/.*"(access_)?token" *: *"([^"]+)".*/\2/p' | head -1) || true
  [ -n "$token" ] || die "镜像仓库里还没有 $s@$rev（或获取匿名 token 失败）"
  auth=(-H "Authorization: Bearer $token")
fi

manifest=$(curl -fsS ${auth[@]+"${auth[@]}"} -H "Accept: $accept" \
  "$base/v2/$repo/manifests/$rev") ||
  die "镜像仓库里还没有 $s@$rev。请先提交同步：https://github.com/sreyun/docker-registry-mirrors/issues/new?template=sync-model.yml （标题写 huggingface.co/$s）"

# 解析清单：每行「sha256 大小 相对路径」。路径必须安全（不能是绝对路径或含 ..），防止写到目录外
list=$(printf '%s' "$manifest" | "$PY" -c '
import json, re, sys
m = json.load(sys.stdin)
ok = re.compile(r"^[A-Za-z0-9_][A-Za-z0-9._-]*(/[A-Za-z0-9_][A-Za-z0-9._-]*)*$")
print("rev", m.get("annotations", {}).get("org.opencontainers.image.revision", "?"))
for l in m.get("layers", []):
    a = l.get("annotations", {})
    p = a.get("org.cncf.model.filepath") or a.get("org.opencontainers.image.title", "")  # ModelPack 注解优先，兼容旧格式
    d = l.get("digest", "")
    if not ok.match(p) or ".." in p.split("/") or not re.fullmatch(r"sha256:[a-f0-9]{64}", d):
        sys.exit("清单里有不安全的文件路径：" + p)
    print(d[7:], int(l.get("size", 0)), p)
' | tr -d '\r') || die "无法解析模型清单" # Windows 版 Python 输出 CRLF

commit=$(printf '%s\n' "$list" | awk '$1=="rev"{print $2}')
n=$(printf '%s\n' "$list" | grep -vc '^rev ')
echo "下载 $s@$rev（提交 ${commit:0:12}，$n 个文件）→ $dir"
mkdir -p "$dir"
i=0
while read -r -u 3 d size p; do
  [ "$d" = rev ] && continue
  i=$((i + 1))
  f="$dir/$p"
  mkdir -p "$(dirname "$f")"
  if [ -f "$f" ] && [ "$(stat -c %s "$f" 2>/dev/null || stat -f %z "$f")" = "$size" ] && [ "$(sha "$f")" = "$d" ]; then
    echo "[$i/$n] 已存在 $p"; continue
  fi
  echo "[$i/$n] $p"
  curl -fL -# --retry 5 -C - ${auth[@]+"${auth[@]}"} -o "$f.partial" "$base/v2/$repo/blobs/sha256:$d"
  [ "$(sha "$f.partial")" = "$d" ] || { rm -f "$f.partial"; die "校验失败：$p（重新运行即可）"; }
  mv "$f.partial" "$f"
done 3< <(printf '%s\n' "$list")

echo "完成。vLLM 运行：vllm serve $dir --served-model-name $s"
