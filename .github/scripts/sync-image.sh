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

REPO=${GITHUB_REPOSITORY:?}
RUN_URL="${GITHUB_SERVER_URL:-https://github.com}/${REPO}/actions/runs/${GITHUB_RUN_ID:-0}"
ISSUE=${ISSUE_NUMBER:-}
MAX_IMAGES=20

# 规范化之后的镜像引用：域名[:端口]/路径(/路径...)(:标签 | @sha256:摘要)；不含空格、引号、$、反引号等任何 shell 元字符
REF_RE='^[a-z0-9]+([.-][a-z0-9]+)*(:[0-9]{1,5})?(/[a-z0-9]+(([._]|__|-+)[a-z0-9]+)*)+(:[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}|@sha256:[a-f0-9]{64})$'

say() { # 回复到 issue；同时写入运行摘要（手动触发时在 Actions 页面查看）
  local msg=$1
  if [ -n "$ISSUE" ]; then printf '%s\n' "$msg" | gh issue comment "$ISSUE" -R "$REPO" --body-file - >/dev/null || true; fi
  if [ -n "${GITHUB_STEP_SUMMARY:-}" ]; then printf '%s\n\n' "$msg" >> "$GITHUB_STEP_SUMMARY"; fi
  printf '%s\n' "$msg"
}

close_issue() { # $1 = succeeded | failure
  [ -n "$ISSUE" ] || return 0
  if [ "$1" = succeeded ]; then
    gh issue edit "$ISSUE" -R "$REPO" --add-label "sync image succeeded" >/dev/null || true
    gh issue close "$ISSUE" -R "$REPO" --reason completed >/dev/null || true
  else
    gh issue edit "$ISSUE" -R "$REPO" --add-label "sync image failure" >/dev/null || true
    gh issue close "$ISSUE" -R "$REPO" --reason "not planned" >/dev/null || true
  fi
}

out() { [ -n "${GITHUB_OUTPUT:-}" ] && printf '%s\n' "$1" >> "$GITHUB_OUTPUT" || true; }

# 用户输入中可能有反引号等字符：回显到 Markdown 前去掉，避免破坏格式
clean() { printf '%s' "$1" | tr -d '`\r\n' | cut -c1-200; }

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
  case $first in index.docker.io | registry-1.docker.io) first=docker.io ;; esac
  if [ "$first" = docker.io ] && [[ $rest != */* ]]; then rest="library/$rest"; fi
  img="$first/$rest"
  last=${img##*/}
  if [[ $last != *:* ]] && [[ $img != *@sha256:* ]]; then img="$img:latest"; fi
  printf '%s' "$img"
}

prepare() {
  local raw token norm list="" bad="" n=0 event=${GITHUB_EVENT_NAME:-}
  if [ "$event" = issues ] || [ "$event" = issue_comment ]; then
    case "${AUTHOR_ASSOC:-NONE}" in
      OWNER | MEMBER | COLLABORATOR) ;;
      *)
        # 公开模式下，评论重试也只允许 issue 作者本人
        if [ "${ALLOW_PUBLIC_SYNC:-false}" != true ] || [ "${IS_ISSUE_AUTHOR:-false}" != true ]; then
          if [ "$event" = issue_comment ]; then
            say "只有维护者（或公开模式下的 issue 作者）可以触发同步。"
          else
            say "感谢提交！为防止滥用，镜像同步目前只对仓库成员开放。需要同步的镜像可以在本 issue 下留言说明用途，维护者会评论 \`/sync\` 代为同步。"
            close_issue failure
          fi
          out "allowed=false"
          return 0
        fi
        ;;
    esac
    raw=${ISSUE_TITLE:-}
    if [ "$event" = issue_comment ] && [ -n "$ISSUE" ]; then # 重试：重新打开并清掉上次的结果标签
      gh issue reopen "$ISSUE" -R "$REPO" >/dev/null 2>&1 || true
      gh issue edit "$ISSUE" -R "$REPO" --remove-label "sync image failure" --remove-label "sync image succeeded" >/dev/null 2>&1 || true
    fi
  else
    raw=${INPUT_IMAGES:-}
  fi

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

human() { awk -v b="$1" 'BEGIN{ if (b >= 1073741824) printf "%.1f GB", b/1073741824; else if (b >= 1048576) printf "%.0f MB", b/1048576; else printf "%d KB", b/1024 }'; }

set_public() { # SWR 仓库名：去掉标签 / 摘要，/ 编码为 %24
  local img=$1 repo
  if [[ $img == *@sha256:* ]]; then repo=${img%@*}; else repo=${img%:*}; fi
  local resp
  resp=$(hcloud SWR UpdateRepo --namespace="$NAMESPACE" --repository="${repo//\//%24}" --is_public=true 2>&1 || true)
  [ "$resp" = "{}" ]
}

sync() {
  local ok=0 fail=0 multi=${MULTI_ARCH:-all} report=""
  tmp=$(mktemp -d) # 全局变量：EXIT trap 在函数返回后执行，读不到 local
  trap 'rm -rf "${tmp:-}" "$HOME/.hcloud"' EXIT
  local region
  region=$(printf '%s' "$REGISTRY" | sed -nE 's#^swr\.([a-z0-9-]+)\..*#\1#p')
  hcloud configure set --cli-profile=default --cli-lang=en --cli-mode=AKSK --cli-region="${region:-cn-east-3}" \
    --cli-access-key="$HW_AK" --cli-secret-key="$HW_SK" --cli-agree-privacy-statement=true >/dev/null

  local img target status info archs size digest
  while IFS= read -r img; do
    [ -n "$img" ] || continue
    if ! [[ $img =~ $REF_RE ]]; then # 纵深防御：prepare 已校验，这里再查一次
      fail=$((fail + 1)); continue
    fi
    target="$REGISTRY/$NAMESPACE/$img"
    echo "::group::$img"
    if ! skopeo inspect --retry-times 3 --raw "docker://$img" > "$tmp/src.json" 2> "$tmp/err"; then
      report+="### ❌ \`$img\`"$'\n'"$(inspect_hint "$img" "$(cat "$tmp/err")")"$'\n\n'
      fail=$((fail + 1)); echo "::endgroup::"; continue
    fi
    digest=$(skopeo manifest-digest "$tmp/src.json")
    info=$(python3 .github/scripts/manifest_info.py "$img" "$tmp/src.json" "$multi")
    archs=$(printf '%s' "$info" | sed -n 1p)
    size=$(printf '%s' "$info" | sed -n 2p)

    if skopeo inspect --retry-times 2 --raw "docker://$target" > "$tmp/dst.json" 2>/dev/null &&
       [ "$(skopeo manifest-digest "$tmp/dst.json")" = "$digest" ]; then
      status="目标仓库已有相同摘要的镜像，跳过复制"
    else
      # --preserve-digests 保证与源镜像摘要一致；源镜像格式需要转换时会失败，此时退回普通复制
      if ! timeout 120m skopeo copy --retry-times 3 --multi-arch "$multi" --preserve-digests "docker://$img" "docker://$target" 2> "$tmp/err" &&
         ! timeout 120m skopeo copy --retry-times 3 --multi-arch "$multi" "docker://$img" "docker://$target" 2> "$tmp/err"; then
        report+="### ❌ \`$img\`"$'\n'"复制失败：$(clean "$(grep -m1 -iE 'error|denied|timeout|reset' "$tmp/err" || tail -1 "$tmp/err")")"$'\n\n'
        fail=$((fail + 1)); echo "::endgroup::"; continue
      fi
      status="同步完成"
    fi

    local pub="已设为公开，无需登录即可拉取"
    set_public "$img" || pub="⚠️ 设为公开失败，拉取前可能需要 docker login $REGISTRY"
    [ "$multi" = all ] || archs="$archs（仅同步了 linux/amd64）"
    report+="$(cat <<EOF
### ✅ \`$img\`
$status · 架构：$archs · 大小约 $size · $pub
摘要 \`$digest\`

\`\`\`sh
docker pull $target
docker tag $target $img
\`\`\`
docker-compose：\`image: $target\`

EOF
)"$'\n\n'
    ok=$((ok + 1))
    echo "::endgroup::"
  done <<< "${IMAGES:-}"

  local hint=""
  if [ "$fail" -gt 0 ] && [ -n "$ISSUE" ]; then hint=$'\n\n'"> 修正 issue 标题后评论 \`/retry\` 即可重试。"; fi
  say "$(printf '%s\n[运行详情](%s)%s' "$report" "$RUN_URL" "$hint")"
  if [ "$fail" -eq 0 ] && [ "$ok" -gt 0 ]; then
    close_issue succeeded
  else
    close_issue failure
    exit 1
  fi
}

failed() { # 意外失败（例如登录失败）：issue 仍未关闭时回复并关闭
  [ -n "$ISSUE" ] || return 0
  local state
  state=$(gh issue view "$ISSUE" -R "$REPO" --json state --jq .state 2>/dev/null || echo OPEN)
  [ "$state" = OPEN ] || return 0
  say "同步失败（[运行详情](${RUN_URL})）。请确认镜像名正确且镜像公开可拉取；可以修改 issue 标题后评论 \`/retry\` 重试。"
  close_issue failure
}

case "${1:-}" in
  prepare) prepare ;;
  sync) sync ;;
  failed) failed ;;
  *) echo "用法：$0 prepare|sync|failed" >&2; exit 2 ;;
esac
