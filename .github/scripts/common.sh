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

# 主目标（推送的仓库）由 REGISTRY / NAMESPACE / TARGET_LAYOUT 等变量描述：
#   GitHub 版：仓库变量，或 SYNC_TARGETS 密钥（JSON，多个目标，见 internal/targets），由 setup_targets 转换
#   私有化部署：同步服务按网页上配置的目标仓库设置
# init_target_vars 由这些变量计算派生变量；setup_targets 之后需要重新计算。
init_target_vars() {
  # 结果里给用户看的仓库地址：私有化部署时推送用 compose 内部地址（如 registry:5000），客户端用 PUBLIC_REGISTRY
  PUB_REG=${PUBLIC_REGISTRY:-${REGISTRY:-}}
  # 客户端脚本 / 命令行的 MIRROR 写法；HTTP 仓库带 http:// 前缀
  MIRROR_ARG="$PUB_REG/${NAMESPACE:-}"
  # 客户端是否走 HTTP：私有化部署前面有 HTTPS 反向代理时，推送走内部 HTTP、客户端走 HTTPS
  PUBLIC_PLAIN=${PUBLIC_PLAIN_HTTP:-${REGISTRY_PLAIN_HTTP:-false}}
  [ "$PUBLIC_PLAIN" = true ] && MIRROR_ARG="http://$MIRROR_ARG"
  # 主目标压平路径时（阿里云 / 腾讯云个人版），下载脚本需要同样的规则：在命令前加 LAYOUT=flat
  LAYOUT_ENV=""
  [ "${TARGET_LAYOUT:-nested}" = flat ] && LAYOUT_ENV="LAYOUT=flat "

  # 访问目标仓库的参数：HTTP（自带的 registry:2）或自签名证书
  ORAS_T=() ORAS_TO=() SKOPEO_T=() SKOPEO_DST=()
  if [ "${REGISTRY_PLAIN_HTTP:-}" = true ]; then ORAS_T=(--plain-http) ORAS_TO=(--to-plain-http)
  elif [ "${REGISTRY_INSECURE:-}" = true ]; then ORAS_T=(--insecure) ORAS_TO=(--to-insecure); fi
  # skopeo 关闭 TLS 校验后会自动回退到 HTTP
  if [ "${REGISTRY_PLAIN_HTTP:-}" = true ] || [ "${REGISTRY_INSECURE:-}" = true ]; then
    SKOPEO_T=(--tls-verify=false) SKOPEO_DST=(--dest-tls-verify=false)
  fi
}
init_target_vars

# skopeo 命令：Alpine 等发行版的 skopeo 不读取 CONTAINERS_REGISTRIES_CONF 环境变量，同步服务生成的
# registries.conf（Docker Hub 镜像源、内网 HTTP 仓库）需要用 --registries-conf 显式指定
SKOPEO=(skopeo)
[ -n "${CONTAINERS_REGISTRIES_CONF:-}" ] && [ -f "$CONTAINERS_REGISTRIES_CONF" ] && SKOPEO+=(--registries-conf "$CONTAINERS_REGISTRIES_CONF")

# GitHub 版配置了 SYNC_TARGETS（多个目标）时：登录全部目标、准备 Harbor 项目，并把主目标写入 REGISTRY 等变量。
# 只在 sync 阶段调用（prepare 阶段拿不到任何密钥）。
setup_targets() {
  [ -n "${SYNC_TARGETS:-}" ] && [ "${SYNC_TARGETS_READY:-}" != true ] || return 0
  local out
  out=$(swr-mirror targets env) || { echo "目标仓库配置有误（SYNC_TARGETS）" >&2; exit 1; }
  eval "$out" # 输出已由 swr-mirror 校验并加引号
  export REGISTRY NAMESPACE TARGET_TYPE TARGET_LAYOUT REGISTRY_PLAIN_HTTP REGISTRY_INSECURE
  init_target_vars
}

# 把推送地址换成客户端地址
show() { printf '%s' "$PUB_REG${1#"${REGISTRY:-}"}"; }

# 逻辑路径（如 docker.io/library/nginx）在主目标命名空间下的仓库名：flat 布局时压平成一级
target_repo() {
  if [ "${TARGET_LAYOUT:-nested}" = flat ]; then swr-mirror targets repo "$1"; else printf '%s' "$1"; fi
}

is_swr() { [ "${TARGET_TYPE:-}" = huawei ] || [[ ${REGISTRY:-} == swr.*.myhuaweicloud.com ]]; }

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

# 私有化部署：每一项的结构化结果另外写一行 JSON（RESULTS_FILE），供同步服务统计、通知、漏洞扫描使用。
# $1 ok|fail $2 条目（与 prepare 输出的写法一致）$3 类别 image|model|file|hf $4 主仓库推送地址 $5 摘要 $6 大小（字节）$7 失败原因
result() {
  [ -n "${RESULTS_FILE:-}" ] || return 0
  jq -nc --arg s "$1" --arg i "$2" --arg k "$3" --arg r "${4:-}" --arg d "${5:-}" --arg n "${6:-0}" --arg e "${7:-}" \
    '{ok: ($s == "ok"), item: $i, kind: $k, ref: $r, digest: $d, size: (($n | tonumber?) // 0), error: $e}' >> "$RESULTS_FILE" 2>/dev/null || true
}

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

# 设为公开并输出一句说明（以「 · 」开头，便于直接拼在结果行后面）；$1 主目标中的仓库名 $2 动作（拉取 / 下载）。
# 只有华为云 SWR 需要调用接口（目标配置了 public）；阿里云、腾讯云、Harbor 等由仓库自身的权限控制，不输出任何内容。
publish_note() {
  is_swr || return 0
  swr-mirror targets publish "$1" "$2" || true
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

# 复制到主目标以外的其他目标仓库（swr-mirror targets copy，oras copy 原样复制、摘要不变），输出 Markdown 列表；
# 只配置了一个目标时什么也不输出。复制失败只给出警告，不影响主目标的结果。
# $1 主目标完整引用（含标签或摘要） $2 逻辑路径（含标签或摘要，如 docker.io/library/nginx:1.27）
extra_copy() {
  local p=$2 repo ref out
  if [[ $p == *@sha256:* ]]; then repo=${p%@*} ref=${p#*@}; else repo=${p%:*} ref=${p##*:}; fi
  out=$(swr-mirror targets copy "$1" "$repo" "$ref" 2>/dev/null) || out="⚠️ 复制到其他目标仓库失败"
  [ -n "$out" ] || return 0
  printf '其他目标仓库：\n'
  printf '%s\n' "$out" | sed 's/^/- /'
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
