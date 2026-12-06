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
$LOCAL && MAX_IMAGES=100 # 私有化同步服务：提交需要管理令牌，放宽上限
OLLAMA_HOST=registry.ollama.ai # Ollama 模型仓库：不支持 /v2/ 探测，skopeo 用不了，改用 oras

# 规范化之后的镜像引用：域名[:端口]/路径(/路径...)(:标签 | @sha256:摘要)；不含空格、引号、$、反引号等任何 shell 元字符
REF_RE='^[a-z0-9]+([.-][a-z0-9]+)*(:[0-9]{1,5})?(/[a-z0-9]+(([._]|__|-+)[a-z0-9]+)*)+(:[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}|@sha256:[a-f0-9]{64})$'

# 名称规范化（补全 docker.io、library/、latest，ollama.com → registry.ollama.ai）由 swr-mirror 完成，
# 与命令行工具共用 internal/names 中的同一套规则（工作流先用 .github/actions/swr-mirror 编译）。
normalize() { swr-mirror normalize image "$1" 2>/dev/null; }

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
    norm=$(normalize "$token") || norm=""
    if [[ $norm =~ $REF_RE ]]; then # Go 已校验；这里再用正则把关（纵深防御）
      case $'\n'"$list" in *$'\n'"$norm"$'\n'*) ;; *) list+="$norm"$'\n' ;; esac
    else
      bad+="- \`$(clean "$token")\`"$'\n'
    fi
  done < <(printf '%s\n' "$raw" | sed 's/#.*$//' | tr ',;\t ' '\n\n\n\n')

  if [ -n "$bad" ]; then
    say "$(printf '以下内容不是有效的镜像名，已跳过：\n%s\n镜像名格式：域名/路径:标签（或 @sha256:摘要），例如 docker.io/vllm/vllm-openai:latest、ghcr.io/owner/app:v1；不能包含空格、引号、美元符号等字符。' "$bad")"
  fi
  # 上游不存在的（名字写错、标签不存在）提前拦下，并给出纠正建议
  upstream_filter "" "$list"
  list=$CHECKED
  say_missing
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

repo_of() { # 去掉标签 / 摘要得到仓库名
  if [[ $1 == *@sha256:* ]]; then printf '%s' "${1%@*}"; else printf '%s' "${1%:*}"; fi
}

sync() {
  local ok=0 fail=0 multi=${MULTI_ARCH:-all} report=""
  tmp=$(mktemp -d) # 全局变量：EXIT trap 在函数返回后执行，读不到 local
  trap 'rm -rf "${tmp:-}"' EXIT
  setup_targets # GitHub 版配置了多个目标仓库（SYNC_TARGETS）时登录并确定主目标

  local img path prepo trepo target status info archs size bytes digest tdigest model usage hint
  while IFS= read -r img; do
    [ -n "$img" ] || continue
    if ! [[ $img =~ $REF_RE ]]; then # 纵深防御：prepare 已校验，这里再查一次
      fail=$((fail + 1)); continue
    fi
    path=$img
    # TARGET_STRIP_HOST=true：目标路径去掉域名（KubeSphere 批量同步沿用的 ks/<路径> 布局）
    if [ "${TARGET_STRIP_HOST:-}" = true ]; then path=${img#*/}; fi
    # 主目标是 flat 布局（阿里云 / 腾讯云个人版）时仓库名压平成一级，标签不变
    prepo=$(repo_of "$path")
    trepo=$(target_repo "$prepo")
    target="$REGISTRY/$NAMESPACE/$trepo${path#"$prepo"}"
    model=false; [[ $img == "$OLLAMA_HOST"/* ]] && model=true
    echo "::group::$img"
    if $model; then
      oras manifest fetch "$img" > "$tmp/src.json" 2> "$tmp/err"
    else
      "${SKOPEO[@]}" inspect --retry-times 3 --raw "docker://$img" > "$tmp/src.json" 2> "$tmp/err"
    fi || {
      hint=$(inspect_hint "$img" "$(cat "$tmp/err")")
      report+="### ❌ \`$img\`"$'\n'"$hint"$'\n\n'
      result fail "$img" image "" "" 0 "$hint"
      fail=$((fail + 1)); echo "::endgroup::"; continue
    }
    digest=$(skopeo manifest-digest "$tmp/src.json")
    info=$(swr-mirror manifest-info "$img" "$tmp/src.json" "$multi")
    archs=$(printf '%s' "$info" | sed -n 1p)
    size=$(printf '%s' "$info" | sed -n 2p)
    bytes=$(printf '%s' "$info" | sed -n 3p); [[ $bytes =~ ^[0-9]+$ ]] || bytes=0
    if $model; then archs="Ollama 模型"; elif [ "$multi" != all ]; then archs="$archs（仅同步了 linux/amd64）"; fi
    # 同步策略的大小上限（私有化部署在网页「设置」中配置；按单个架构的压缩大小计算）
    if [ "${MAX_IMAGE_BYTES:-0}" -gt 0 ] && [ "$bytes" -gt "$MAX_IMAGE_BYTES" ]; then
      report+="### ❌ \`$img\`"$'\n'"镜像约 $size，超过同步策略的上限 $(human "$MAX_IMAGE_BYTES")。"$'\n\n'
      result fail "$img" image "" "$digest" "$bytes" "超过大小上限"
      fail=$((fail + 1)); echo "::endgroup::"; continue
    fi

    tdigest=$digest
    if "${SKOPEO[@]}" inspect --retry-times 2 "${SKOPEO_T[@]}" --raw "docker://$target" > "$tmp/dst.json" 2>/dev/null &&
       [ "$(skopeo manifest-digest "$tmp/dst.json")" = "$digest" ]; then
      status="目标仓库已有相同摘要的镜像，跳过复制"
    else
      if $model; then
        timeout 120m oras copy "${ORAS_TO[@]}" "$img" "$target" > /dev/null 2> "$tmp/err"
      else
        # --preserve-digests 保证与源镜像摘要一致；源镜像格式需要转换时会失败，此时退回普通复制
        timeout 120m "${SKOPEO[@]}" copy --retry-times 3 "${SKOPEO_DST[@]}" --multi-arch "$multi" --preserve-digests "docker://$img" "docker://$target" 2> "$tmp/err" ||
          timeout 120m "${SKOPEO[@]}" copy --retry-times 3 "${SKOPEO_DST[@]}" --multi-arch "$multi" "docker://$img" "docker://$target" 2> "$tmp/err"
      fi || {
        hint="复制失败：$(clean "$(grep -m1 -iE 'error|denied|timeout|reset' "$tmp/err" || tail -1 "$tmp/err")")"
        report+="### ❌ \`$img\`"$'\n'"$hint"$'\n\n'
        result fail "$img" image "" "$digest" "$bytes" "$hint"
        fail=$((fail + 1)); echo "::endgroup::"; continue
      }
      status="同步完成"
      # 只同步了部分架构（或格式经过转换）时，目标仓库里的清单摘要与源镜像不同：结果记录目标中的实际摘要，
      # 漏洞扫描与按摘要拉取都用它
      if ! $model && "${SKOPEO[@]}" inspect --retry-times 2 "${SKOPEO_T[@]}" --raw "docker://$target" > "$tmp/dst.json" 2>/dev/null; then
        tdigest=$(skopeo manifest-digest "$tmp/dst.json") || tdigest=$digest
      fi
    fi
    # 一并复制 cosign 签名、证明与 SBOM（sha256-<摘要>.sig/.att/.sbom 标签），下游可以照常校验签名。
    # 只同步了部分架构时摘要已经改变，签名对不上，不复制。
    local sigs="" suf stag
    if [ "${COPY_SIGNATURES:-}" = true ] && ! $model && [ "$multi" = all ]; then
      for suf in sig att sbom; do
        stag="sha256-${digest#sha256:}.$suf"
        "${SKOPEO[@]}" inspect --retry-times 2 --raw "docker://$(repo_of "$img"):$stag" > /dev/null 2>&1 || continue
        if "${SKOPEO[@]}" copy --retry-times 3 "${SKOPEO_DST[@]}" --preserve-digests "docker://$(repo_of "$img"):$stag" "docker://$(repo_of "$target"):$stag" > /dev/null 2> "$tmp/err"; then
          sigs+=" $suf"
          extra_copy "$(repo_of "$target"):$stag" "$(repo_of "$path"):$stag" > /dev/null || true
        else
          echo "复制 $stag 失败：$(tail -1 "$tmp/err")"
        fi
      done
      [ -z "$sigs" ] || status+=" · 已复制签名与证明（${sigs# }）"
    fi

    local pub show_target
    pub=$(publish_note "$trepo" 拉取)
    show_target=$(show "$target")
    local extra
    extra=$(extra_copy "$target" "$path")
    if $model; then
      local m=${img#"$OLLAMA_HOST"/}; m=${m#library/}
      # Ollama 客户端无法直接从 SWR 拉取（换 token 时 SWR 不认它的签名），用脚本下载到本机模型目录
      usage="$(cat <<EOF
\`\`\`sh
curl -fsSL $TOOLS_URL/ollama-pull.sh | MIRROR=$MIRROR_ARG ${LAYOUT_ENV}bash -s -- $m
ollama run $m
\`\`\`
Ollama 作为 Linux 服务运行时，模型目录归 ollama 用户所有，请用 \`sudo -u ollama\` 执行上面的 bash 部分，或把目录作为第二个参数传入。
EOF
)"
    else
      usage="$(cat <<EOF
\`\`\`sh
docker pull $show_target
docker tag $show_target $img
\`\`\`
docker-compose：\`image: $show_target\`
EOF
)"
    fi
    result ok "$img" "$($model && echo model || echo image)" "$target" "$tdigest" "$bytes"
    report+="### ✅ \`$img\`"$'\n'"$status · 类型/架构：$archs · 大小约 $size$pub"$'\n'"摘要 \`$tdigest\`"$'\n'"${extra:+$extra$'\n'}"$'\n'"$usage"$'\n\n'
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
