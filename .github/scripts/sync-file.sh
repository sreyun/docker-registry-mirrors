#!/usr/bin/env bash
# 文件同步到华为云 SWR：把 GitHub Release 附件打包成 OCI 制品（oras push），国内可匿名 curl 下载。
#
#   prepare  校验下载地址并做权限判断（这一步拿不到任何华为云密钥）
#   sync     下载、推送、设为公开、回复下载命令
#   failed   工作流意外失败时回复并关闭 issue
#
# 存放位置：<REGISTRY>/<NAMESPACE>/files/github.com/<owner>/<repo>:<release 标签>__<文件名>
# 安全约定同 sync-image.sh：外部输入只经环境变量读取，严格正则校验，sync 阶段再校验一次。
set -euo pipefail

LABEL="sync file"
KIND="文件"
# shellcheck source=common.sh
source "$(dirname "$0")/common.sh"

MAX_FILES=10
# 手动运行（需仓库写权限，如 WPECS 按组件目录批量预同步）放宽到 100 个；已同步过的地址直接复用，重复运行很快
case ${GITHUB_EVENT_NAME:-} in workflow_dispatch | local) MAX_FILES=100 ;; esac
MAX_BYTES=$((2 * 1024 * 1024 * 1024)) # 单个文件上限 2 GiB
# 私有化部署的同步策略可以设置更小的上限
if [[ ${MAX_FILE_BYTES:-} =~ ^[0-9]+$ ]] && [ "$MAX_FILE_BYTES" -gt 0 ] && [ "$MAX_FILE_BYTES" -lt "$MAX_BYTES" ]; then MAX_BYTES=$MAX_FILE_BYTES; fi
# 可选：GitHub 下载加速前缀（私有化部署无代理时使用），例如 https://ghproxy.example.com/ → https://ghproxy.example.com/https://github.com/...
GH_PREFIX=${GITHUB_PROXY:-}
[[ -z $GH_PREFIX || $GH_PREFIX =~ ^https?://[A-Za-z0-9.:-]+(/[A-Za-z0-9._/-]*)?$ ]] || { echo "GITHUB_PROXY 不合法，已忽略" >&2; GH_PREFIX=""; }
[ -z "$GH_PREFIX" ] || GH_PREFIX="${GH_PREFIX%/}/"
ARTIFACT_TYPE=application/vnd.sreyun.file.v1

# 只接受 GitHub Release 附件；各段只允许安全字符（不含引号、空格、$、反引号等）
URL_RE='^https://github\.com/([A-Za-z0-9][A-Za-z0-9-]{0,38})/([A-Za-z0-9][A-Za-z0-9._-]{0,99})/releases/download/([A-Za-z0-9._+%-]{1,128})/([A-Za-z0-9._+%-]{1,200})$'

# 地址规范化与 URL → 仓库 / 标签的映射由 swr-mirror 完成，与命令行工具（internal/names.File）共用同一套规则。
# swr-mirror normalize file 输出：<url>\t<仓库>\t<标签>\t<文件名>
normalize_url() { swr-mirror normalize file "$1" 2>/dev/null | cut -f1; }

# URL → 仓库名与标签（确定性映射）。输出两行：仓库名、标签
map_url() {
  [[ $1 =~ $URL_RE ]] || return 1
  swr-mirror normalize file "$1" | cut -f2,3 | tr '\t' '\n'
}

prepare() {
  local raw token u list="" bad="" n=0
  check_access || return 0
  case ${GITHUB_EVENT_NAME:-} in
    issues | issue_comment) raw=${ISSUE_TITLE:-} ;;
    *) raw=${INPUT_URLS:-} ;;
  esac

  while IFS= read -r token; do
    [ -n "$token" ] || continue
    n=$((n + 1))
    if [ "$n" -gt "$MAX_FILES" ]; then say "一次最多同步 $MAX_FILES 个文件，超出的部分已忽略。"; break; fi
    u=$(normalize_url "$token") || u=""
    if [[ $u =~ $URL_RE ]]; then
      case $'\n'"$list" in *$'\n'"$u"$'\n'*) ;; *) list+="$u"$'\n' ;; esac
    else
      bad+="- \`$(clean "$token")\`"$'\n'
    fi
  done < <(printf '%s\n' "$raw" | tr ',;\t ' '\n\n\n\n')

  if [ -n "$bad" ]; then
    say "$(printf '以下内容不是可同步的下载地址，已跳过：\n%s\n目前只支持 GitHub Release 附件，格式：https://github.com/<用户>/<仓库>/releases/download/<标签>/<文件名>' "$bad")"
  fi
  upstream_filter "" "$list"
  list=$CHECKED
  say_missing
  if [ -z "$list" ]; then
    close_issue failure
    out "allowed=false"
    return 0
  fi

  local delim="URLS_$(od -An -N8 -tx1 /dev/urandom | tr -d ' \n')"
  out "allowed=true"
  out "urls<<$delim"
  out "${list%$'\n'}"
  out "$delim"
  say "$(printf '开始同步（[运行详情](%s)）：\n%s' "$RUN_URL" "$(printf '%s' "$list" | sed '/^$/d; s/.*/- `&`/')")"
}

sync() {
  local ok=0 fail=0 report=""
  tmp=$(mktemp -d) # 全局变量：EXIT trap 在函数返回后执行，读不到 local
  trap 'rm -rf "${tmp:-}"' EXIT
  setup_targets # GitHub 版配置了多个目标仓库（SYNC_TARGETS）时登录并确定主目标

  local u repo trepo tag file target len digest size status m src
  while IFS= read -r u; do
    [ -n "$u" ] || continue
    if ! [[ $u =~ $URL_RE ]]; then fail=$((fail + 1)); continue; fi # 纵深防御
    file=${BASH_REMATCH[4]}
    { read -r repo; read -r tag; } < <(map_url "$u")
    trepo=$(target_repo "$repo") # 主目标中的仓库名（flat 布局时压平）
    target="$REGISTRY/$NAMESPACE/$trepo:$tag"
    echo "::group::$u"

    # 已同步过同一个地址：直接复用（Release 附件一般不会变）
    if m=$(oras manifest fetch "${ORAS_T[@]}" "$target" 2>/dev/null) &&
       src=$(printf '%s' "$m" | jq -r '.annotations["org.opencontainers.image.source"] // empty') && [ "$src" = "$u" ]; then
      digest=$(printf '%s' "$m" | jq -r '.layers[0].digest')
      size=$(printf '%s' "$m" | jq -r '.layers[0].size')
      status="已同步过，直接复用"
    else
      len=$(curl -fsSIL --retry 3 "$GH_PREFIX$u" | tr -d '\r' | awk 'tolower($1)=="content-length:" {v=$2} END {print v+0}')
      if [ "$len" -gt "$MAX_BYTES" ]; then
        report+="### ❌ \`$u\`"$'\n'"文件超过 $(human "$MAX_BYTES") 上限（约 $(human "$len")）。"$'\n\n'
        result fail "$u" file "" "" "$len" "超过大小上限"
        fail=$((fail + 1)); echo "::endgroup::"; continue
      fi
      rm -rf "$tmp/f" && mkdir -p "$tmp/f"
      if ! curl -fL --retry 3 --max-filesize "$MAX_BYTES" -o "$tmp/f/$file" "$GH_PREFIX$u" 2> "$tmp/err"; then
        report+="### ❌ \`$u\`"$'\n'"下载失败：$(clean "$(tail -1 "$tmp/err")")（请确认地址可公开访问）"$'\n\n'
        result fail "$u" file "" "" 0 "下载失败"
        fail=$((fail + 1)); echo "::endgroup::"; continue
      fi
      # oras 只接受相对路径；文件名会写进 org.opencontainers.image.title，oras pull 时还原
      if ! (cd "$tmp/f" && timeout 60m oras push "${ORAS_T[@]}" "$target" --artifact-type "$ARTIFACT_TYPE" \
             --annotation "org.opencontainers.image.source=$u" "$file:application/octet-stream" > /dev/null 2> "$tmp/err"); then
        report+="### ❌ \`$u\`"$'\n'"推送失败：$(clean "$(grep -m1 -iE 'error|denied|timeout' "$tmp/err" || tail -1 "$tmp/err")")"$'\n\n'
        result fail "$u" file "" "" 0 "推送失败"
        fail=$((fail + 1)); echo "::endgroup::"; continue
      fi
      digest="sha256:$(sha256sum "$tmp/f/$file" | cut -c1-64)"
      size=$(stat -c %s "$tmp/f/$file")
      status="同步完成"
    fi

    local pub show_target
    pub=$(publish_note "$trepo" 下载)
    show_target=$(show "$target")
    local extra manual
    extra=$(extra_copy "$target" "$repo:$tag")
    if is_swr; then # SWR：匿名 token 的地址固定
      manual="$(cat <<EOF
T=\$(curl -fsS "https://$REGISTRY/swr/auth/v2/registry/auth/?service=$REGISTRY&scope=repository:$NAMESPACE/$trepo:pull" | sed -E 's/.*"token":"([^"]+)".*/\\1/')
curl -fL -H "Authorization: Bearer \$T" -o $file "https://$REGISTRY/v2/$NAMESPACE/$trepo/blobs/$digest"
# 或者：oras pull $target
EOF
)"
    else
      manual="oras pull $([ "$PUBLIC_PLAIN" = true ] && echo '--plain-http ')$show_target"
      [ "$PUBLIC_PLAIN" = true ] && manual+=$'\n'"# 或者：curl -fL -o $file http://$PUB_REG/v2/$NAMESPACE/$trepo/blobs/$digest（仓库需允许匿名拉取）"
    fi
    result ok "$u" file "$target" "$digest" "$size"
    report+="$(cat <<EOF
### ✅ \`$file\`
来源 $u
$status · 大小 $(human "$size")$pub
sha256 \`${digest#sha256:}\`
${extra}

\`\`\`sh
curl -fsSL $TOOLS_URL/file-pull.sh | MIRROR=$MIRROR_ARG ${LAYOUT_ENV}bash -s -- $u
\`\`\`
<details><summary>不用脚本：直接 curl / oras</summary>

\`\`\`sh
$manual
\`\`\`
</details>

EOF
)"$'\n\n'
    ok=$((ok + 1))
    echo "::endgroup::"
  done <<< "${URLS:-}"

  finish "$report" "$ok" "$fail"
}

case "${1:-}" in
  prepare) prepare ;;
  sync) sync ;;
  failed) failed ;;
  map) map_url "$(normalize_url "${2:-}")" ;; # 调试用：查看 URL 对应的仓库与标签
  *) echo "用法：$0 prepare|sync|failed|map <url>" >&2; exit 2 ;;
esac
