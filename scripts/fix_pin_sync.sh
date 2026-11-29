#!/bin/sh
# 修复升级 ChromeOS 或从 U 盘试启动后，设置锁屏 PIN 码提示“内部错误”的问题
# 原因：Cr50 PinWeaver 哈希树与 /home/.shadow/low_entropy_creds 缓存不同步（kHashTreeOutOfSync）
#
# 警告：执行前请确认你的账号使用 Google 账号密码登录，而非仅靠本地 PIN 加密。
# 用法（在平板 VT2 或 SSH 中以 root 运行）：
#   sh /usr/share/mrbland/fix_pin_sync.sh

set -eu
export PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin

if [ "$(id -u)" -ne 0 ]; then
  echo "错误: 请使用 root 权限运行本脚本" >&2
  exit 1
fi

CRED_DIR="/home/.shadow/low_entropy_creds"
if [ ! -e "${CRED_DIR}" ]; then
  echo "未发现 ${CRED_DIR}，无需重置。"
  exit 0
fi

echo "================ 重要安全提示 ================"
echo "本操作将备份并重置 PinWeaver 本地缓存 (${CRED_DIR})。"
echo "请确认你当前账号是通过 Google 密码（而非纯 PIN）登录！"
echo "=============================================="
printf "确认继续请输入 YES: "
read -r CONFIRM
if [ "${CONFIRM}" != "YES" ]; then
  echo "已取消操作。"
  exit 0
fi

STAMP="$(date +%Y%m%d_%H%M%S)"
BAK_DIR="${CRED_DIR}.bak_${STAMP}"
mv "${CRED_DIR}" "${BAK_DIR}"
sync

echo "已备份旧缓存至: ${BAK_DIR}"
echo "正在重启 cryptohomed 以重建与 Cr50 同步的 PinWeaver 缓存..."
initctl restart cryptohomed
sleep 2
initctl status cryptohomed

echo ""
echo "修复完成！请【退出登录并重新登录】或【重启平板】（reboot），以确保所有用户目录挂载刷新，"
echo "之后即可在「设置 -> 安全和隐私设置 -> 锁屏和登录」中正常设置 PIN 码。"
