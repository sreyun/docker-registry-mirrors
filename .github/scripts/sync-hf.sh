#!/usr/bin/env bash
# HuggingFace 模型同步到华为云 SWR（OCI 制品，每个文件一层），供 vLLM / Transformers 等在国内使用。
#
#   prepare  校验模型名并做权限判断（这一步拿不到任何华为云密钥）
#   sync     逐个文件下载 → 推送 blob → 生成清单、打标签、设为公开、回复用法
#   failed   工作流意外失败时回复并关闭 issue
#
# 存放位置：<REGISTRY>/<NAMESPACE>/models/huggingface.co/<org>/<name>（小写），标签为完整提交 sha 与分支名；
# 清单符合 CNCF ModelPack 规范（https://github.com/modelpack/model-spec），可用 modctl 等工具直接拉取。
# 文件逐个流式处理，磁盘只需容纳最大的单个文件；大文件按 HF 提供的 sha256 断点续传（已推送的跳过）。
set -euo pipefail

LABEL="sync model"
KIND="模型"
# shellcheck source=common.sh
source "$(dirname "$0")/common.sh"

MAX_MODELS=3
MAX_BYTES=$(( ${HF_MAX_GB:-40} * 1024 * 1024 * 1024 ))
# 私有化部署的同步策略（网页「设置」）可以另外设置上限
if [[ ${MAX_HF_BYTES:-} =~ ^[0-9]+$ ]] && [ "$MAX_HF_BYTES" -gt 0 ]; then MAX_BYTES=$MAX_HF_BYTES; fi
MODELPACK_TYPE=application/vnd.cncf.model.manifest.v1+json # CNCF ModelPack 清单的 artifactType
NAME_RE='^[A-Za-z0-9][A-Za-z0-9._-]{0,95}/[A-Za-z0-9][A-Za-z0-9._-]{0,95}$'
REV_RE='^[A-Za-z0-9_][A-Za-z0-9._-]{0,99}$'
# 下载地址：私有化部署可指向镜像站（HF_ENDPOINT=https://hf-mirror.com，由同步服务转为 HF_ENDPOINT_SYNC）
HF_BASE=${HF_ENDPOINT_SYNC:-https://huggingface.co}
[[ $HF_BASE =~ ^https?://[A-Za-z0-9.:-]+(/[A-Za-z0-9._/-]*)?$ ]] || HF_BASE=https://huggingface.co
HF_BASE=${HF_BASE%/}
HF_AUTH=() # 受限模型需要 HF_TOKEN（已在 HuggingFace 页面同意许可）
[ -n "${HF_TOKEN:-}" ] && HF_AUTH=(-H "Authorization: Bearer $HF_TOKEN")

# 输入 → org/name@rev；支持 huggingface.co / hf.co 网址、/tree/<分支> 与 @<分支>
# 由 swr-mirror 完成，与命令行工具（internal/names.HF）共用同一套规则
normalize() { swr-mirror normalize hf "$1" 2>/dev/null | tr '\t' '@'; }

valid() { local n=${1%@*} r=${1#*@}; [[ $n =~ $NAME_RE && $r =~ $REV_RE && $n != *..* ]]; }

prepare() {
  local raw token m list="" bad="" n=0
  check_access || return 0
  case ${GITHUB_EVENT_NAME:-} in
    issues | issue_comment) raw=${ISSUE_TITLE:-} ;;
    *) raw=${INPUT_MODELS:-} ;;
  esac
  while IFS= read -r token; do
    [ -n "$token" ] || continue
    n=$((n + 1))
    if [ "$n" -gt "$MAX_MODELS" ]; then say "一次最多同步 $MAX_MODELS 个模型，超出的部分已忽略。"; break; fi
    m=$(normalize "$token") || m=""
    if valid "$m"; then # 纵深防御：再用正则把关
      case $'\n'"$list" in *$'\n'"$m"$'\n'*) ;; *) list+="$m"$'\n' ;; esac
    else
      bad+="- \`$(clean "$token")\`"$'\n'
    fi
  done < <(printf '%s\n' "$raw" | tr ',;\t ' '\n\n\n\n')

  if [ -n "$bad" ]; then
    say "$(printf '以下内容不是有效的模型名，已跳过：\n%s\n格式：huggingface.co/<组织>/<模型>，例如 huggingface.co/Qwen/Qwen3-0.6B；指定分支或提交写成 Qwen/Qwen3-0.6B@<分支>。' "$bad")"
  fi
  upstream_filter "huggingface.co/" "$list"
  list=$CHECKED
  say_missing
  if [ -z "$list" ]; then close_issue failure; out "allowed=false"; return 0; fi

  local delim="MODELS_$(od -An -N8 -tx1 /dev/urandom | tr -d ' \n')"
  out "allowed=true"
  out "models<<$delim"
  out "${list%$'\n'}"
  out "$delim"
  say "$(printf '开始同步（[运行详情](%s)）：\n%s' "$RUN_URL" "$(printf '%s' "$list" | sed '/^$/d; s/@main$//; s/.*/- `huggingface.co\/&`/')")"
}

sync() {
  local ok=0 fail=0 report=""
  tmp=$(mktemp -d) # 全局变量：EXIT trap 在函数返回后执行，读不到 local
  trap 'rm -rf "${tmp:-}"' EXIT
  setup_targets # GitHub 版配置了多个目标仓库（SYNC_TARGETS）时登录并确定主目标

  local m name rev repo trepo R commit kind path size sha got total nfiles reused status err short existing upgrade
  while IFS= read -r m; do
    [ -n "$m" ] || continue
    valid "$m" || { fail=$((fail + 1)); continue; } # 纵深防御
    name=${m%@*} rev=${m#*@}
    repo="models/huggingface.co/$(printf '%s' "$name" | tr 'A-Z' 'a-z')"
    trepo=$(target_repo "$repo") # 主目标中的仓库名（flat 布局时压平）
    R="$REGISTRY/$NAMESPACE/$trepo"
    echo "::group::$name@$rev"

    # 文件列表、大小上限、受限模型判断由 swr-mirror（internal/hfsource）完成
    if ! swr-mirror modelpack plan "$name" "$rev" "$MAX_BYTES" > "$tmp/plan" 2> "$tmp/err"; then
      err=$(clean "$(sed 's/^错误：//' "$tmp/err" | tail -1)")
      report+="### ❌ \`$name@$rev\`"$'\n'"$err"$'\n\n'
      result fail "$m" hf "" "" 0 "$err"
      fail=$((fail + 1)); echo "::endgroup::"; continue
    fi
    commit=$(awk -F'\t' '$1=="commit"{print $2}' "$tmp/plan")
    [[ $commit =~ ^[a-f0-9]{40}$ ]] || { report+="### ❌ \`$name@$rev\`"$'\n'"无法确定提交 sha"$'\n\n'; fail=$((fail + 1)); echo "::endgroup::"; continue; }
    total=0 nfiles=0 reused=0 err="" upgrade=false
    : > "$tmp/layers"

    # 已是 ModelPack 格式的同一提交：跳过；旧格式（v1.1 及以前）：复用已有文件，只重新生成清单完成升级
    existing=$(oras manifest fetch "${ORAS_T[@]}" "$R:$commit" 2>/dev/null || true)
    if [ -n "$existing" ] && grep -q "\"artifactType\":\"$MODELPACK_TYPE\"" <<<"$existing"; then
      status="目标仓库已有该提交，跳过上传"
      total=$(awk -F'\t' '$1=="file"{s+=$3} END{print s+0}' "$tmp/plan")
      nfiles=$(grep -c '^file' "$tmp/plan")
    else
      [ -n "$existing" ] && upgrade=true
      # 计划文件走 fd 3，避免循环里的 curl / oras 读到 stdin
      while IFS=$'\t' read -r -u 3 kind path size sha; do
        [ "$kind" = file ] || continue
        nfiles=$((nfiles + 1))
        if [ "$sha" != - ] && oras blob fetch "${ORAS_T[@]}" --descriptor "$R@sha256:$sha" > /dev/null 2>&1; then
          reused=$((reused + 1)); echo "已存在：$path"
        else
          echo "下载：$path（$(human "$size")）"
          rm -f "$tmp/blob"
          if ! curl -fsSL --retry 5 --retry-all-errors "${HF_AUTH[@]}" -o "$tmp/blob" "$HF_BASE/$name/resolve/$commit/$path" 2> "$tmp/err"; then
            err="下载 $path 失败：$(clean "$(tail -1 "$tmp/err")")"; break
          fi
          got=$(sha256sum "$tmp/blob" | cut -c1-64)
          if [ "$sha" != - ] && [ "$got" != "$sha" ]; then err="$path 校验失败"; break; fi
          sha=$got size=$(stat -c %s "$tmp/blob")
          if ! timeout 60m oras blob push "${ORAS_T[@]}" "$R@sha256:$sha" "$tmp/blob" > /dev/null 2> "$tmp/err"; then
            err="推送 $path 失败：$(clean "$(grep -m1 -iE 'error|denied|timeout' "$tmp/err" || tail -1 "$tmp/err")")"; break
          fi
          rm -f "$tmp/blob"
        fi
        total=$((total + size))
        printf '%s\t%s\t%s\n' "$path" "$size" "$sha" >> "$tmp/layers"
      done 3< "$tmp/plan"

      if [ -z "$err" ]; then
        # 生成 CNCF ModelPack 清单与 config（swr-mirror modelpack build），先推 config，再推清单
        local lic=() cfgdigest
        while IFS= read -r l; do [ -n "$l" ] && lic+=(--license "$l"); done < <(awk -F'\t' '$1=="license"{print $2}' "$tmp/plan")
        if cfgdigest=$(swr-mirror modelpack build --name "$name" --commit "$commit" --source "https://huggingface.co/$name/tree/$commit" \
             "${lic[@]}" --layers "$tmp/layers" --out "$tmp/mp" 2> "$tmp/err"); then
          oras blob push "${ORAS_T[@]}" "$R@sha256:$cfgdigest" "$tmp/mp/config.json" > /dev/null 2> "$tmp/err" &&
            oras manifest push "${ORAS_T[@]}" "$R:$commit" "$tmp/mp/manifest.json" > /dev/null 2>> "$tmp/err" ||
            err="推送清单失败：$(clean "$(tail -1 "$tmp/err")")"
        else
          err="生成清单失败：$(clean "$(tail -1 "$tmp/err")")"
        fi
      fi
      if [ -n "$err" ]; then
        report+="### ❌ \`$name@$rev\`"$'\n'"$err（已推送的文件会保留，评论 \`/retry\` 可续传）"$'\n\n'
        result fail "$m" hf "" "" "$total" "$err"
        fail=$((fail + 1)); echo "::endgroup::"; continue
      fi
      status="同步完成（$nfiles 个文件，复用已有 $reused 个）"
      if $upgrade; then status="已升级为 CNCF ModelPack 格式（$nfiles 个文件，复用已有 $reused 个）"; fi
    fi

    # 分支名标签指向本次提交；提交 sha 标签不可变，可用于固定版本
    [ "$rev" = "$commit" ] || oras tag "${ORAS_T[@]}" "$R:$commit" "$rev" > /dev/null 2>&1 || true
    local pub
    pub=$(publish_note "$trepo" 下载)
    # 其他目标仓库：提交 sha 与分支名两个标签都复制（第二次只传清单）
    local extra
    extra=$(extra_copy "$R:$commit" "$repo:$commit")
    [ "$rev" = "$commit" ] || extra_copy "$R:$commit" "$repo:$rev" > /dev/null || true
    short=${name#*/}
    result ok "$m" hf "$R:$rev" "$(oras manifest fetch "${ORAS_T[@]}" --descriptor "$R:$commit" 2>/dev/null | jq -r '.digest // empty')" "$total"
    local arg=$name; [ "$rev" = main ] || arg="$name@$rev"
    report+="$(cat <<EOF
### ✅ \`huggingface.co/$arg\`
$status · 共 $(human "$total") · 提交 \`${commit:0:12}\`$pub
${extra}

\`\`\`sh
# 下载到 ./$short（断点续传、逐个校验 sha256）
curl -fsSL $TOOLS_URL/hf-pull.sh | MIRROR=$MIRROR_ARG ${LAYOUT_ENV}bash -s -- $arg

# vLLM 本机运行
vllm serve ./$short --served-model-name $name

# 或者用容器（vllm/vllm-openai 镜像可在本仓库同步）
docker run --gpus all -p 8000:8000 -v "\$PWD/$short:/models/$short" \\
  $PUB_REG/$NAMESPACE/docker.io/vllm/vllm-openai:latest --model /models/$short --served-model-name $name
\`\`\`

EOF
)"$'\n\n'
    ok=$((ok + 1))
    echo "::endgroup::"
  done <<< "${MODELS:-}"

  finish "$report" "$ok" "$fail"
}

case "${1:-}" in
  prepare) prepare ;;
  sync) sync ;;
  failed) failed ;;
  *) echo "用法：$0 prepare|sync|failed" >&2; exit 2 ;;
esac
