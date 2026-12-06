#!/usr/bin/env bash
# sync-image.sh / sync-file.sh 共用的函数。使用前需设置 LABEL（如 "sync image"）与 KIND（如 "镜像"）。
# shellcheck disable=SC2034  # 部分变量由引用方使用

# 两种运行环境：GitHub Actions（结果回复到 issue），或私有化同步服务 swr-mirror serve
# （GITHUB_EVENT_NAME=local，结果写入 GITHUB_STEP_SUMMARY 指向的任务结果文件，JOB_URL / TOOLS_URL 指向同步服务）。
REPO=${GITHUB_REPOSITORY:-sreyun/docker-registry-mirrors}
RUN_URL=${JOB_URL:-"${GITHUB_SERVER_URL:-https://github.com}/${REPO}/actions/runs/${GITHUB_RUN_ID:-0}"}
ISSUE=${ISSUE_NUMBER:-}
TOOLS_URL=${TOOLS_URL:-"https://cdn.jsdelivr.net/gh/${REPO}@main/tools"} # jsDelivr 国内一般可访问
LOCAL=false; [ "${GITHUB_EVENT_NAME:-}" = local ] && LOCAL=true

# 结果里给用户看的仓库地址：私有化部署时推送用 compose 内部地址（如 registry:5000），客户端用 PUBLIC_REGISTRY
PUB_REG=${PUBLIC_REGISTRY:-${REGISTRY:-}}
# 客户端脚本 / 命令行的 MIRROR 写法；HTTP 仓库带 http:// 前缀
MIRROR_ARG="$PUB_REG/${NAMESPACE:-}"
# 客户端是否走 HTTP：私有化部署前面有 HTTPS 反向代理时，推送走内部 HTTP、客户端走 HTTPS
PUBLIC_PLAIN=${PUBLIC_PLAIN_HTTP:-${REGISTRY_PLAIN_HTTP:-false}}
[ "$PUBLIC_PLAIN" = true ] && MIRROR_ARG="http://$MIRROR_ARG"
# 把推送地址换成客户端地址
show() { printf '%s' "$PUB_REG${1#"${REGISTRY:-}"}"; }

# 访问目标仓库的参数：HTTP（自带的 registry:2）或自签名证书
ORAS_T=() ORAS_TO=() SKOPEO_T=() SKOPEO_DST=()
if [ "${REGISTRY_PLAIN_HTTP:-}" = true ]; then ORAS_T=(--plain-http) ORAS_TO=(--to-plain-http)
elif [ "${REGISTRY_INSECURE:-}" = true ]; then ORAS_T=(--insecure) ORAS_TO=(--to-insecure); fi
# skopeo 关闭 TLS 校验后会自动回退到 HTTP
if [ "${REGISTRY_PLAIN_HTTP:-}" = true ] || [ "${REGISTRY_INSECURE:-}" = true ]; then
  SKOPEO_T=(--tls-verify=false) SKOPEO_DST=(--dest-tls-verify=false)
fi

is_swr() { [[ ${REGISTRY:-} == swr.*.myhuaweicloud.com ]]; }

say() { # 回复到 issue；同时写入运行摘要（手动触发时在 Actions 页面查看）
  local msg=$1
  if [ -n "$ISSUE" ]; then printf '%s\n' "$msg" | gh issue comment "$ISSUE" -R "$REPO" --body-file - >/dev/null || true; fi
  if [ -n "${GITHUB_STEP_SUMMARY:-}" ]; then printf '%s\n\n' "$msg" >> "$GITHUB_STEP_SUMMARY"; fi
  printf '%s\n' "$msg"
}

close_issue() { # $1 = succeeded | failure
  [ -n "$ISSUE" ] || return 0
  if [ "$1" = succeeded ]; then
    gh issue edit "$ISSUE" -R "$REPO" --add-label "$LABEL succeeded" >/dev/null || true
    gh issue close "$ISSUE" -R "$REPO" --reason completed >/dev/null || true
  else
    gh issue edit "$ISSUE" -R "$REPO" --add-label "$LABEL failure" >/dev/null || true
    gh issue close "$ISSUE" -R "$REPO" --reason "not planned" >/dev/null || true
  fi
}

out() { [ -n "${GITHUB_OUTPUT:-}" ] && printf '%s\n' "$1" >> "$GITHUB_OUTPUT" || true; }

# 用户输入中可能有反引号等字符：回显到 Markdown 前去掉，避免破坏格式
clean() { printf '%s' "$1" | tr -d '`\r\n' | cut -c1-200; }

human() { awk -v b="$1" 'BEGIN{ if (b >= 1073741824) printf "%.1f GB", b/1073741824; else if (b >= 1048576) printf "%.0f MB", b/1048576; else printf "%d KB", b/1024 }'; }

# 权限判断；不允许时回复并输出 allowed=false，返回 1。允许且是评论重试时，重新打开 issue 并清掉上次的结果标签。
check_access() {
  local event=${GITHUB_EVENT_NAME:-}
  [ "$event" = issues ] || [ "$event" = issue_comment ] || return 0
  case "${AUTHOR_ASSOC:-NONE}" in
    OWNER | MEMBER | COLLABORATOR) ;;
    *)
      # 公开模式下，评论重试也只允许 issue 作者本人
      if [ "${ALLOW_PUBLIC_SYNC:-false}" != true ] || [ "${IS_ISSUE_AUTHOR:-false}" != true ]; then
        if [ "$event" = issue_comment ]; then
          say "只有维护者（或公开模式下的 issue 作者）可以触发同步。"
        else
          say "感谢提交！为防止滥用，${KIND}同步目前只对仓库成员开放。可以在本 issue 下留言说明用途，维护者会评论 \`/sync\` 代为同步。"
          close_issue failure
        fi
        out "allowed=false"
        return 1
      fi
      ;;
  esac
  if [ "$event" = issue_comment ] && [ -n "$ISSUE" ]; then
    gh issue reopen "$ISSUE" -R "$REPO" >/dev/null 2>&1 || true
    gh issue edit "$ISSUE" -R "$REPO" --remove-label "$LABEL failure" --remove-label "$LABEL succeeded" >/dev/null 2>&1 || true
  fi
}

# 把 SWR 仓库设为公开；参数是命名空间下的仓库名（不含标签）。
# 由 swr-mirror 直接调用 SWR 管理接口（AK/SK 签名），不再依赖无法固定版本的 hcloud。
set_public_repo() {
  swr-mirror swr set-public "$1" >/dev/null
}

# 设为公开并输出一句说明（以「 · 」开头，便于直接拼在结果行后面）；$1 仓库名 $2 动作（拉取 / 下载）。
# 只有华为云 SWR 需要调用接口；registry:2、Harbor 等由仓库自身的权限控制，不输出任何内容。
publish_note() {
  is_swr || return 0
  if set_public_repo "$1"; then printf ' · 已设为公开，无需登录即可%s' "$2"; else printf ' · ⚠️ 设为公开失败，%s前可能需要登录' "$2"; fi
}


# 回复汇总结果并关闭 issue；$1 报告 $2 成功数 $3 失败数
finish() {
  local report=$1 ok=$2 fail=$3 hint=""
  if [ "$fail" -gt 0 ] && [ -n "$ISSUE" ]; then hint=$'\n\n'"> 修正 issue 标题后评论 \`/retry\` 即可重试。"; fi
  say "$(printf '%s\n[运行详情](%s)%s' "$report" "$RUN_URL" "$hint")"
  if [ "$fail" -eq 0 ] && [ "$ok" -gt 0 ]; then
    close_issue succeeded
  else
    close_issue failure
    exit 1
  fi
}

# 复制到额外同步目标（见 extra-target.sh；未配置 EXTRA_REGISTRY 时什么也不做），输出一行回复文字。
# $1 主目标完整引用（含标签或摘要） $2 命名空间下的路径（含标签或摘要）
extra_copy() {
  [ -n "${EXTRA_REGISTRY:-}" ] || return 0
  local p=$2 repo ref out
  if [[ $p == *@sha256:* ]]; then repo=${p%@*} ref=${p#*@}; else repo=${p%:*} ref=${p##*:}; fi
  if out=$(bash "$(dirname "${BASH_SOURCE[0]}")/extra-target.sh" "$1" "$repo" "$ref" 2>&1); then
    printf '额外目标：`%s`' "$(clean "$out")"
  else
    printf '⚠️ 额外目标复制失败：%s' "$(clean "$out")"
  fi
}

# 提交同步前检查上游是否存在（swr-mirror check）：不存在的移出列表，并给出原因与纠正建议；
# 网络问题等无法确认的照常同步。
# 用法：upstream_filter <检查时加的前缀> <每行一项的列表>
# 结果：全局变量 CHECKED（保留的列表，每行一项）与 MISSING（Markdown 说明）
upstream_filter() {
  local prefix=$1 item status name reason sugg s
  CHECKED="" MISSING=""
  if ! command -v swr-mirror >/dev/null; then CHECKED=$2; return 0; fi
  while IFS= read -r item; do
    [ -n "$item" ] || continue
    # 输出一行：状态 \t 名称 \t 原因 \t 建议1|建议2（字段中的制表符、换行、反引号已由 swr-mirror 去掉）
    status="" name="" reason="" sugg=""
    IFS=$'\t' read -r status name reason sugg < <(swr-mirror check --tsv "$prefix$item" 2>/dev/null || true) || true
    if [ "$status" != missing ]; then # ok / unknown，以及检查本身出错时都照常同步
      CHECKED+="$item"$'\n'
      continue
    fi
    MISSING+="- \`$(clean "$prefix$item")\`：$(clean "${reason:-上游不存在}")"$'\n'
    if [ -n "$sugg" ]; then
      MISSING+="  你要的是不是："$'\n'
      while IFS= read -r s; do [ -n "$s" ] && MISSING+="  - \`$(clean "$s")\`"$'\n'; done < <(printf '%s\n' "$sugg" | tr '|' '\n')
    fi
  done <<<"$2"
}

# 把 upstream_filter 的结果回复到 issue
say_missing() {
  [ -n "$MISSING" ] || return 0
  say "$(printf '以下内容在上游不存在，已跳过：\n%s\n修改 issue 标题后评论 `/retry` 即可重新同步。' "$MISSING")"
}

failed() { # 意外失败（例如登录失败）：issue 仍未关闭时回复并关闭
  [ -n "$ISSUE" ] || return 0
  local state
  state=$(gh issue view "$ISSUE" -R "$REPO" --json state --jq .state 2>/dev/null || echo OPEN)
  [ "$state" = OPEN ] || return 0
  say "同步失败（[运行详情](${RUN_URL})）。请确认${KIND}地址正确且公开可访问；可以修改 issue 标题后评论 \`/retry\` 重试。"
  close_issue failure
}
