#!/usr/bin/env bash
# Fork 后一键初始化：开启 Issues 与 Actions、创建同步用的标签、设置仓库变量、检查 / 录入密钥。
# 需要已登录的 GitHub CLI（gh auth login），在 Fork 出来的仓库目录里运行，或用 --repo 指定。
#
#   bash tools/setup-fork.sh --registry swr.cn-east-3.myhuaweicloud.com --namespace myorg
#   bash tools/setup-fork.sh --registry swr.cn-east-3.myhuaweicloud.com --namespace myorg --add-targets
#
# 选项：
#   --repo <所有者/仓库>        默认当前目录对应的仓库
#   --registry <地址>          华为云 SWR 地址，如 swr.cn-east-3.myhuaweicloud.com
#   --namespace <名称>         SWR 组织名（需先在 SWR 控制台创建）
#   --public-sync              允许任何人通过 Issue 触发同步（默认只允许仓库成员）
#   --add-targets              交互式配置多个目标仓库（华为云 / 阿里云 / 腾讯云 / Harbor / 通用），保存为 SYNC_TARGETS 密钥
#   --targets <文件>           从 JSON 文件读取多个目标仓库，保存为 SYNC_TARGETS 密钥（格式见 README）
#   --extra-registry <地址>    旧方式：一个额外同步目标（建议改用 --add-targets）
#   --extra-namespace <名称>   旧方式：额外目标的命名空间
#   --extra-layout nested|flat 旧方式：额外目标不支持多级仓库名时用 flat
#   --yes                      不逐项确认
set -euo pipefail

repo="" registry="" namespace="" public=false extra_registry="" extra_namespace="" extra_layout="" yes=false
add_targets=false targets_file=""
while [ $# -gt 0 ]; do
  case $1 in
    --repo) repo=$2; shift 2 ;;
    --registry) registry=$2; shift 2 ;;
    --namespace) namespace=$2; shift 2 ;;
    --public-sync) public=true; shift ;;
    --add-targets) add_targets=true; shift ;;
    --targets) targets_file=$2; shift 2 ;;
    --extra-registry) extra_registry=$2; shift 2 ;;
    --extra-namespace) extra_namespace=$2; shift 2 ;;
    --extra-layout) extra_layout=$2; shift 2 ;;
    --yes | -y) yes=true; shift ;;
    -h | --help) sed -n '2,19p' "$0"; exit 0 ;;
    *) echo "未知选项：$1" >&2; exit 2 ;;
  esac
done

die() { echo "错误：$*" >&2; exit 1; }
info() { echo "==> $*"; }
confirm() { $yes && return 0; read -r -p "$1 [Y/n] " a; [ -z "$a" ] || [[ $a =~ ^[Yy] ]]; }
ask() { local v; read -r -p "$1" v; printf '%s' "$v"; }
ask_secret() { local v; read -r -s -p "$1" v; echo >&2; printf '%s' "$v"; }
# JSON 字符串转义（只处理反斜杠与引号；输入已排除控制字符）
json_str() { local s=$1; s=${s//\\/\\\\}; s=${s//\"/\\\"}; printf '"%s"' "$s"; }

command -v gh >/dev/null || die "需要 GitHub CLI：https://cli.github.com/"
gh auth status >/dev/null 2>&1 || die "请先运行 gh auth login"
[ -n "$repo" ] || repo=$(gh repo view --json nameWithOwner -q .nameWithOwner 2>/dev/null) || die "无法确定仓库，请用 --repo 指定"
[[ $repo =~ ^[A-Za-z0-9-]+/[A-Za-z0-9._-]+$ ]] || die "仓库名不合法：$repo"
[ -z "$targets_file" ] || [ -r "$targets_file" ] || die "无法读取 $targets_file"
info "仓库：$repo"

[ -n "$registry" ] || read -r -p "华为云 SWR 地址（如 swr.cn-east-3.myhuaweicloud.com）：" registry
[ -n "$namespace" ] || read -r -p "SWR 组织名：" namespace
[[ $registry =~ ^swr\.[a-z0-9-]+\.myhuaweicloud\.com$ ]] || die "SWR 地址格式应为 swr.<区域>.myhuaweicloud.com"
[[ $namespace =~ ^[a-z0-9][a-z0-9._-]{0,63}$ ]] || die "组织名不合法：$namespace"

# 1. Fork 默认关闭 Issues 与 Actions
if confirm "开启 Issues（同步请求通过 Issue 提交）？"; then gh repo edit "$repo" --enable-issues >/dev/null && info "已开启 Issues"; fi
if confirm "开启 Actions？"; then
  gh api -X PUT "repos/$repo/actions/permissions" -F enabled=true -f allowed_actions=all >/dev/null && info "已开启 Actions"
fi

# 2. 标签
for kind in image file model; do
  gh label create "sync $kind" -R "$repo" --color 1dfd38 --force >/dev/null
  gh label create "sync $kind succeeded" -R "$repo" --color 5ac4b8 --force >/dev/null
  gh label create "sync $kind failure" -R "$repo" --color 58a20c --force >/dev/null
done
info "已创建 9 个同步标签"

# 3. 仓库变量（非敏感）。REGISTRY / NAMESPACE 也用于已同步清单与存储报告（SWR 接口）
gh variable set REGISTRY -R "$repo" --body "$registry" >/dev/null
gh variable set NAMESPACE -R "$repo" --body "$namespace" >/dev/null
gh variable set ALLOW_PUBLIC_SYNC -R "$repo" --body "$public" >/dev/null
info "已设置变量 REGISTRY=$registry NAMESPACE=$namespace ALLOW_PUBLIC_SYNC=$public"
if [ -n "$extra_registry" ]; then
  [[ $extra_registry =~ ^[A-Za-z0-9.-]+(:[0-9]{1,5})?$ ]] || die "额外目标地址不合法"
  [ -n "$extra_namespace" ] || die "设置了 --extra-registry 时必须同时设置 --extra-namespace"
  gh variable set EXTRA_REGISTRY -R "$repo" --body "$extra_registry" >/dev/null
  gh variable set EXTRA_NAMESPACE -R "$repo" --body "$extra_namespace" >/dev/null
  gh variable set EXTRA_LAYOUT -R "$repo" --body "${extra_layout:-nested}" >/dev/null
  info "已设置额外同步目标 $extra_registry/$extra_namespace（布局 ${extra_layout:-nested}）"
fi

# 4. 多个目标仓库（SYNC_TARGETS 密钥，JSON）。密码只在内存中拼接后交给 gh，不落盘
add_target() { # 交互录入一个目标，输出 JSON 对象
  local type reg ns user pass ak sk layout pub def_layout def_reg
  while :; do
    type=$(ask "类型（huawei / aliyun / tencent / harbor / generic）：")
    case $type in huawei | aliyun | tencent | harbor | generic) break ;; *) echo "请输入列出的类型之一" >&2 ;; esac
  done
  case $type in
    huawei) def_reg=swr.cn-east-3.myhuaweicloud.com; def_layout=nested ;;
    aliyun) def_reg=registry.cn-hangzhou.aliyuncs.com; def_layout=flat ;;
    tencent) def_reg=ccr.ccs.tencentyun.com; def_layout=flat ;;
    *) def_reg=""; def_layout=nested ;;
  esac
  reg=$(ask "仓库地址${def_reg:+（回车使用 $def_reg）}："); reg=${reg:-$def_reg}
  [[ $reg =~ ^[A-Za-z0-9.-]+(:[0-9]{1,5})?$ ]] || die "仓库地址不合法：$reg"
  ns=$(ask "命名空间 / 项目：")
  [[ $ns =~ ^[a-z0-9]+([._/-][a-z0-9]+)*$ ]] || die "命名空间不合法：$ns"
  if [ "$type" = huawei ]; then
    ak=$(ask_secret "AK（输入不回显）："); sk=$(ask_secret "SK（输入不回显）：")
    [[ $ak =~ ^[A-Za-z0-9]{8,128}$ && $sk =~ ^[A-Za-z0-9]{8,128}$ ]] || die "AK / SK 格式不正确"
  else
    user=$(ask "用户名（匿名可推送的仓库留空）：")
    [ -z "$user" ] || pass=$(ask_secret "密码（输入不回显）：")
    [[ $user != *[[:space:]]* && $pass != *$'\n'* ]] || die "用户名不能包含空白"
  fi
  layout=$(ask "路径布局 nested / flat（回车使用 $def_layout）："); layout=${layout:-$def_layout}
  [[ $layout == nested || $layout == flat ]] || die "布局只能是 nested 或 flat"
  pub=true
  if [ "$type" = huawei ] || [ "$type" = harbor ]; then confirm "同步的仓库（Harbor：自动创建的项目）设为公开？" || pub=false; fi
  printf '{"type":%s,"registry":%s,"namespace":%s,"layout":%s,"public":%s' "$(json_str "$type")" "$(json_str "$reg")" "$(json_str "$ns")" "$(json_str "$layout")" "$pub"
  [ -z "${user:-}" ] || printf ',"username":%s,"password":%s' "$(json_str "$user")" "$(json_str "${pass:-}")"
  [ -z "${ak:-}" ] || printf ',"ak":%s,"sk":%s' "$(json_str "$ak")" "$(json_str "$sk")"
  printf '}'
}

if [ -n "$targets_file" ]; then
  gh secret set SYNC_TARGETS -R "$repo" < "$targets_file"
  info "已从 $targets_file 设置密钥 SYNC_TARGETS"
elif $add_targets; then
  echo "配置多个目标仓库：第一个是主仓库（从海外拉取后推送到这里），其余从主仓库复制。"
  items=()
  if confirm "把 $registry/$namespace 作为主仓库（需要再输入一次 AK/SK）？"; then
    ak=$(ask_secret "AK（输入不回显）："); sk=$(ask_secret "SK（输入不回显）：")
    [[ $ak =~ ^[A-Za-z0-9]{8,128}$ && $sk =~ ^[A-Za-z0-9]{8,128}$ ]] || die "AK / SK 格式不正确"
    items+=("$(printf '{"type":"huawei","registry":%s,"namespace":%s,"public":true,"ak":%s,"sk":%s}' "$(json_str "$registry")" "$(json_str "$namespace")" "$(json_str "$ak")" "$(json_str "$sk")")")
    unset ak sk
  fi
  while [ "${#items[@]}" -eq 0 ] || confirm "再添加一个目标仓库？"; do
    items+=("$(add_target)")
  done
  json="[$(IFS=,; printf '%s' "${items[*]}")]"
  printf '%s' "$json" | gh secret set SYNC_TARGETS -R "$repo"
  unset json items
  info "已设置密钥 SYNC_TARGETS（共配置了目标仓库，内容不再显示）"
fi

# 5. 密钥：只检查是否存在；缺少时由你在提示中输入（gh 不会回显）
have=$(gh secret list -R "$repo" --json name -q '.[].name' 2>/dev/null || true)
need=(HW_ACCESS_KEY HW_SECRET_KEY) # 已同步清单与存储报告调用 SWR 接口
[ -n "$extra_registry" ] && need+=(EXTRA_USERNAME EXTRA_PASSWORD)
for s in "${need[@]}"; do
  if grep -qx "$s" <<<"$have"; then
    info "密钥 $s 已存在"
  elif confirm "缺少密钥 $s，现在录入？"; then
    gh secret set "$s" -R "$repo"
  else
    echo "   之后可运行：gh secret set $s -R $repo"
  fi
done

cat <<EOF

完成。建议：
  - 华为云 AK/SK 使用只授予 SWR 权限的 IAM 子用户
  - 用 Sync Image 模板提一个 Issue 测试，例如标题：docker.io/library/busybox:1.37
  - 命令行工具切换到你的仓库：swr-mirror --mirror $registry/$namespace ...
EOF
