#!/usr/bin/env bash
# 镜像同步到华为云 SWR。
#
#   prepare  校验镜像名并做权限判断（这一步拿不到任何华为云密钥）
#   sync     复制镜像（默认全部架构）、设为公开、回复结果
#   failed   工作流意外失败时回复并关闭 issue
#
# 安全约定：issue 标题任何人都能填写，所有外部输入只经环境变量读取，绝不拼进 shell 代码；
# 镜像名必须通过严格的正则校验，sync 阶段再校验一次（纵深防御）。
set -euo pipefail

LABEL="sync image"
KIND="镜像"
# shellcheck source=common.sh
source "$(dirname "$0")/common.sh"

MAX_IMAGES=20
OLLAMA_HOST=registry.ollama.ai # Ollama 模型仓库：不支持 /v2/ 探测，skopeo 用不了，改用 oras

# 规范化之后的镜像引用：域名[:端口]/路径(/路径...)(:标签 | @sha256:摘要)；不含空格、引号、$、反引号等任何 shell 元字符
REF_RE='^[a-z0-9]+([.-][a-z0-9]+)*(:[0-9]{1,5})?(/[a-z0-9]+(([._]|__|-+)[a-z0-9]+)*)+(:[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}|@sha256:[a-f0-9]{64})$'

# 补全省略的部分：默认 docker.io、官方镜像加 library/、默认标签 latest
normalize() {
  local img first rest last
  img=$(printf '%s' "$1" | tr -d '[:space:]')
  img=${img#docker://}
  case $img in http://* | https://*) img=${img#*://} ;; esac
  first=${img%%/*}
  if [ "$first" = "$img" ] || { [[ $first != *.* ]] && [[ $first != *:* ]] && [ "$first" != localhost ]; }; then
    img="docker.io/$img"
  fi
  first=${img%%/*}
  rest=${img#*/}
  case $first in
    index.docker.io | registry-1.docker.io) first=docker.io ;;
    ollama.com | www.ollama.com) first=$OLLAMA_HOST ;; # 网页地址 ollama.com/library/qwen3 也能用
  esac
  # Docker Hub 官方镜像、Ollama 官方模型都在 library/ 下
  if { [ "$first" = docker.io ] || [ "$first" = "$OLLAMA_HOST" ]; } && [[ $rest != */* ]]; then rest="library/$rest"; fi
  img="$first/$rest"
  last=${img##*/}
  if [[ $last != *:* ]] && [[ $img != *@sha256:* ]]; then img="$img:latest"; fi
  printf '%s' "$img"
}

prepare() {
  local raw token norm list="" bad="" n=0
  check_access || return 0
  case ${GITHUB_EVENT_NAME:-} in
    issues | issue_comment) raw=${ISSUE_TITLE:-} ;;
    *) raw=${INPUT_IMAGES:-} ;;
  esac

  # 支持一次多个镜像：空白、逗号、分号分隔；# 之后到行尾是注释
  while IFS= read -r token; do
    [ -n "$token" ] || continue
    n=$((n + 1))
    if [ "$n" -gt "$MAX_IMAGES" ]; then
      say "一次最多同步 $MAX_IMAGES 个镜像，超出的部分已忽略。"
      break
    fi
    norm=$(normalize "$token")
    if [[ $norm =~ $REF_RE ]]; then
      case $'\n'"$list" in *$'\n'"$norm"$'\n'*) ;; *) list+="$norm"$'\n' ;; esac
    else
      bad+="- \`$(clean "$token")\`"$'\n'
    fi
  done < <(printf '%s\n' "$raw" | sed 's/#.*$//' | tr ',;\t ' '\n\n\n\n')

  if [ -n "$bad" ]; then
    say "$(printf '以下内容不是有效的镜像名，已跳过：\n%s\n镜像名格式：域名/路径:标签（或 @sha256:摘要），例如 docker.io/vllm/vllm-openai:latest、ghcr.io/owner/app:v1；不能包含空格、引号、美元符号等字符。' "$bad")"
  fi
  if [ -z "$list" ]; then
    close_issue failure
    out "allowed=false"
    return 0
  fi

  # 单个镜像且名称被补全时，把 issue 标题改成规范名，方便检索
  if [ -n "$ISSUE" ] && [ "$(printf '%s' "$list" | grep -c .)" = 1 ] && [ "${list%$'\n'}" != "$raw" ]; then
    gh issue edit "$ISSUE" -R "$REPO" --title "${list%$'\n'}" >/dev/null || true
  fi

  local delim="IMAGES_$(od -An -N8 -tx1 /dev/urandom | tr -d ' \n')"
  out "allowed=true"
  out "images<<$delim"
  out "${list%$'\n'}"
  out "$delim"
  say "$(printf '开始同步（[运行详情](%s)）：\n%s' "$RUN_URL" "$(printf '%s' "$list" | sed '/^$/d; s/.*/- `&`/')")"
}

# 源镜像不存在时给出具体建议
inspect_hint() {
  local img=$1 err=$2
  case $err in
    *"manifest unknown"* | *"not found"* | *"MANIFEST_UNKNOWN"*)
      echo "标签不存在：请到镜像仓库确认标签拼写。" ;;
    *"requested access"* | *"unauthorized"* | *"denied"* | *"UNAUTHORIZED"*)
      if [[ $img == docker.io/library/* ]]; then
        echo "Docker Hub 上找不到这个官方镜像。非官方镜像需要写成「用户名/镜像名」，例如 docker.io/vllm/vllm-openai:latest。"
      else
        echo "镜像不存在或是私有镜像（需要登录才能拉取的镜像无法同步）。"
      fi ;;
    *) echo "无法读取源镜像：$(clean "$(printf '%s' "$err" | grep -m1 -iE 'error|denied|unknown|timeout' || printf '%s' "$err" | head -1)")" ;;
  esac
}

set_public() { # 去掉标签 / 摘要得到仓库名
  local img=$1
  if [[ $img == *@sha256:* ]]; then set_public_repo "${img%@*}"; else set_public_repo "${img%:*}"; fi
}

sync() {
  local ok=0 fail=0 multi=${MULTI_ARCH:-all} report=""
  tmp=$(mktemp -d) # 全局变量：EXIT trap 在函数返回后执行，读不到 local
  trap 'rm -rf "${tmp:-}" "$HOME/.hcloud"' EXIT
  hcloud_setup

  local img target status info archs size digest model usage
  while IFS= read -r img; do
    [ -n "$img" ] || continue
    if ! [[ $img =~ $REF_RE ]]; then # 纵深防御：prepare 已校验，这里再查一次
      fail=$((fail + 1)); continue
    fi
    target="$REGISTRY/$NAMESPACE/$img"
    model=false; [[ $img == "$OLLAMA_HOST"/* ]] && model=true
    echo "::group::$img"
    if $model; then
      oras manifest fetch "$img" > "$tmp/src.json" 2> "$tmp/err"
    else
      skopeo inspect --retry-times 3 --raw "docker://$img" > "$tmp/src.json" 2> "$tmp/err"
    fi || {
      report+="### ❌ \`$img\`"$'\n'"$(inspect_hint "$img" "$(cat "$tmp/err")")"$'\n\n'
      fail=$((fail + 1)); echo "::endgroup::"; continue
    }
    digest=$(skopeo manifest-digest "$tmp/src.json")
    info=$(python3 .github/scripts/manifest_info.py "$img" "$tmp/src.json" "$multi")
    archs=$(printf '%s' "$info" | sed -n 1p)
    size=$(printf '%s' "$info" | sed -n 2p)
    if $model; then archs="Ollama 模型"; elif [ "$multi" != all ]; then archs="$archs（仅同步了 linux/amd64）"; fi

    if skopeo inspect --retry-times 2 --raw "docker://$target" > "$tmp/dst.json" 2>/dev/null &&
       [ "$(skopeo manifest-digest "$tmp/dst.json")" = "$digest" ]; then
      status="目标仓库已有相同摘要的镜像，跳过复制"
    else
      if $model; then
        timeout 120m oras copy "$img" "$target" > /dev/null 2> "$tmp/err"
      else
        # --preserve-digests 保证与源镜像摘要一致；源镜像格式需要转换时会失败，此时退回普通复制
        timeout 120m skopeo copy --retry-times 3 --multi-arch "$multi" --preserve-digests "docker://$img" "docker://$target" 2> "$tmp/err" ||
          timeout 120m skopeo copy --retry-times 3 --multi-arch "$multi" "docker://$img" "docker://$target" 2> "$tmp/err"
      fi || {
        report+="### ❌ \`$img\`"$'\n'"复制失败：$(clean "$(grep -m1 -iE 'error|denied|timeout|reset' "$tmp/err" || tail -1 "$tmp/err")")"$'\n\n'
        fail=$((fail + 1)); echo "::endgroup::"; continue
      }
      status="同步完成"
    fi

    local pub="已设为公开，无需登录即可拉取"
    set_public "$img" || pub="⚠️ 设为公开失败，拉取前可能需要 docker login $REGISTRY"
    if $model; then
      local m=${img#"$OLLAMA_HOST"/}; m=${m#library/}
      # Ollama 客户端无法直接从 SWR 拉取（换 token 时 SWR 不认它的签名），用脚本下载到本机模型目录
      usage="$(cat <<EOF
\`\`\`sh
curl -fsSL $TOOLS_URL/ollama-pull.sh | MIRROR=$REGISTRY/$NAMESPACE bash -s -- $m
ollama run $m
\`\`\`
Ollama 作为 Linux 服务运行时，模型目录归 ollama 用户所有，请用 \`sudo -u ollama\` 执行上面的 bash 部分，或把目录作为第二个参数传入。
EOF
)"
    else
      usage="$(cat <<EOF
\`\`\`sh
docker pull $target
docker tag $target $img
\`\`\`
docker-compose：\`image: $target\`
EOF
)"
    fi
    report+="### ✅ \`$img\`"$'\n'"$status · 类型/架构：$archs · 大小约 $size · $pub"$'\n'"摘要 \`$digest\`"$'\n\n'"$usage"$'\n\n'
    ok=$((ok + 1))
    echo "::endgroup::"
  done <<< "${IMAGES:-}"

  finish "$report" "$ok" "$fail"
}

case "${1:-}" in
  prepare) prepare ;;
  sync) sync ;;
  failed) failed ;;
  *) echo "用法：$0 prepare|sync|failed" >&2; exit 2 ;;
esac
