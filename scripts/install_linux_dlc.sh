#!/bin/sh
# 一键安装 ChromeOS Linux 开发环境（Crostini / Baguette）所需的官方 DLC
# 作用：因防 OTA 锁（99999.9.9）会导致 dlcservice 无法匹配版本号，
#       本脚本会短暂移走锁文件、安装 termina-dlc 与 termina-tools-dlc，
#       并通过 trap 确保无论成功、失败或 Ctrl+C 中断都会自动恢复防 OTA 锁！
#
# 用法（在平板 VT2 或 SSH 中以 root 运行）：
#   sh /usr/share/mrbland/install_linux_dlc.sh

set -eu
export PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin

if [ "$(id -u)" -ne 0 ]; then
  echo "错误: 请使用 root 权限运行本脚本" >&2
  exit 1
fi

LOCK_FILE="/mnt/stateful_partition/etc/lsb-release"
LOCK_BAK="/mnt/stateful_partition/etc/lsb-release.lockbak"

restore_ota_lock() {
  if [ -f "${LOCK_BAK}" ]; then
    mv "${LOCK_BAK}" "${LOCK_FILE}"
  else
    mkdir -p "$(dirname "${LOCK_FILE}")"
    printf 'CHROMEOS_RELEASE_VERSION=99999.9.9\n' > "${LOCK_FILE}"
  fi
  initctl restart update-engine >/dev/null 2>&1 || true
  echo "[安全保护] 已恢复防 OTA 锁: $(cat "${LOCK_FILE}" 2>/dev/null || true)"
}

trap restore_ota_lock EXIT INT TERM

echo "[1/3] 临时解除防 OTA 版本号锁以便 dlcservice 匹配真实系统版本..."
if [ -f "${LOCK_FILE}" ]; then
  mv "${LOCK_FILE}" "${LOCK_BAK}"
fi
initctl restart update-engine
sleep 2

echo "[2/3] 开始下载并安装 termina-dlc 与 termina-tools-dlc（可能需要数分钟，请保持联网）..."
for dlc in termina-dlc termina-tools-dlc; do
  echo "--- 正在安装 ${dlc} ---"
  dlcservice_util --install --id="${dlc}"
done

echo "[3/3] DLC 安装完成，校验已安装列表："
dlcservice_util --list

echo ""
echo "接下来请回到 ChromeOS「设置 -> 开发者 -> Linux 开发环境 -> 设置」点击安装。"
echo "如国内网络在下载 Baguette 镜像阶段超时，可配合仓库中的 scripts/download_baguette.py 离线导入。"
