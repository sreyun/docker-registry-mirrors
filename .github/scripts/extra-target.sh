#!/usr/bin/env bash
# 额外同步目标：主目标（华为云 SWR）同步成功后，把同一份内容原样复制到另一个镜像仓库，
# 例如阿里云 ACR、腾讯云 TCR、Harbor 或内网仓库。用 oras copy，摘要保持不变，镜像 / 多架构 / 文件 / 模型都适用。
#
# 用法：extra-target.sh <主目标完整引用> <命名空间下的路径> <标签或 sha256 摘要>
# 环境变量（未设置 EXTRA_REGISTRY 时什么也不做）：
#   EXTRA_REGISTRY    目标仓库地址，如 registry.cn-hangzhou.aliyuncs.com、harbor.example.com
#   EXTRA_NAMESPACE   目标命名空间 / 项目
#   EXTRA_USERNAME / EXTRA_PASSWORD   登录凭据（可为空：匿名可推送的仓库）
#   EXTRA_LAYOUT      nested（默认，保留多级路径）或 flat（/ 换成 _，适合不支持多级仓库名的个人版仓库）
#   EXTRA_PLAIN_HTTP  true 时使用 HTTP（仅用于测试或内网仓库）
# 输出：成功时打印目标完整引用；失败时把原因写到 stderr 并返回非 0（不影响主目标的结果）。
set -euo pipefail

src=${1:?用法：extra-target.sh <主目标引用> <路径> <标签>}
path=${2:?}
ref=${3:?}
[ -n "${EXTRA_REGISTRY:-}" ] || exit 0
: "${EXTRA_NAMESPACE:?设置了 EXTRA_REGISTRY 时必须同时设置 EXTRA_NAMESPACE}"

# 只接受安全字符，防止异常的配置或路径拼进命令
[[ $EXTRA_REGISTRY =~ ^[A-Za-z0-9.-]+(:[0-9]{1,5})?$ ]] || { echo "EXTRA_REGISTRY 不合法" >&2; exit 2; }
[[ $EXTRA_NAMESPACE =~ ^[a-z0-9]+([._/-][a-z0-9]+)*$ ]] || { echo "EXTRA_NAMESPACE 不合法" >&2; exit 2; }
[[ $path =~ ^[a-z0-9]+([._:/-][a-z0-9]+)*$ ]] || { echo "路径不合法：$path" >&2; exit 2; }
[[ $ref =~ ^([A-Za-z0-9_][A-Za-z0-9_.-]{0,127}|sha256:[a-f0-9]{64})$ ]] || { echo "标签不合法：$ref" >&2; exit 2; }

repo=$path
if [ "${EXTRA_LAYOUT:-nested}" = flat ]; then
  repo=$(printf '%s' "$path" | tr '/:' '__')
  # 个人版仓库名一般限制在 64 个字符内：过长时截断并加哈希保证唯一
  if [ "${#repo}" -gt 64 ]; then repo="${repo:0:47}-$(printf '%s' "$path" | sha256sum | cut -c1-16)"; fi
fi
dest="$EXTRA_REGISTRY/$EXTRA_NAMESPACE/$repo"
case $ref in sha256:*) dest_ref="$dest@$ref" ;; *) dest_ref="$dest:$ref" ;; esac

plain=()
if [ "${EXTRA_PLAIN_HTTP:-}" = true ]; then plain=(--to-plain-http); fi
# 主目标本身是 HTTP / 自签名证书的内网仓库时（私有化部署），读取源也要相应处理
if [ "${REGISTRY_PLAIN_HTTP:-}" = true ]; then plain+=(--from-plain-http)
elif [ "${REGISTRY_INSECURE:-}" = true ]; then plain+=(--from-insecure); fi
if [ -n "${EXTRA_USERNAME:-}" ]; then
  login_plain=()
  [ "${EXTRA_PLAIN_HTTP:-}" = true ] && login_plain=(--plain-http)
  printf '%s' "${EXTRA_PASSWORD:-}" | oras login "$EXTRA_REGISTRY" -u "$EXTRA_USERNAME" --password-stdin "${login_plain[@]}" >/dev/null
fi
err=$(mktemp)
trap 'rm -f "$err"' EXIT
if ! timeout 120m oras copy "${plain[@]}" "$src" "$dest_ref" >/dev/null 2>"$err"; then
  echo "复制到额外目标失败：$(grep -m1 -iE 'error|denied|unauthorized|not found' "$err" || tail -1 "$err")" >&2
  exit 1
fi
printf '%s\n' "$dest_ref"
