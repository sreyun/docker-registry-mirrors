#!/usr/bin/env bash
# 登录华为云 SWR：长期登录凭据由 AK/SK 计算——用户名 <区域>@<AK>，密码 = HMAC-SHA256(SK, AK) 的十六进制。
# 运行时现算，只需维护 HW_ACCESS_KEY / HW_SECRET_KEY 一套 secret，轮换 AK 后不会再与登录凭据脱节。
# 用法：AK=... SK=... swr-login.sh <仓库地址，如 swr.cn-east-3.myhuaweicloud.com>
set -euo pipefail
# 配置了多个目标仓库（SYNC_TARGETS）时，由同步脚本（swr-mirror targets env）统一登录全部目标
if [ -n "${SYNC_TARGETS:-}" ]; then echo "使用 SYNC_TARGETS 中的目标仓库配置，跳过这一步"; exit 0; fi
REGISTRY=${1:?用法：swr-login.sh <仓库地址>}
: "${AK:?缺少 AK（HW_ACCESS_KEY）}" "${SK:?缺少 SK（HW_SECRET_KEY）}"
REGION=$(printf '%s' "$REGISTRY" | sed -nE 's#^swr\.([a-z0-9-]+)\..*#\1#p')
REGION=${REGION:-cn-east-3}
LOGIN_PASS=$(printf '%s' "$AK" | openssl dgst -binary -sha256 -hmac "$SK" | od -An -vtx1 | tr -d ' \n')
echo "::add-mask::${LOGIN_PASS}"
printf '%s' "$LOGIN_PASS" | docker login "$REGISTRY" -u "${REGION}@${AK}" --password-stdin
