#!/bin/sh
# 对已挂载的 ChromeOS ROOT 分区打入 mrbland 必需的安全与硬件配置补丁
# 用法：sudo sh scripts/patch_rootfs.sh <ROOT挂载目录>
# 示例：sudo sh scripts/patch_rootfs.sh /mnt/target_root

set -eu

if [ "$#" -ne 1 ]; then
  echo "用法: $0 <已挂载的 ROOT 分区路径>" >&2
  exit 1
fi

ROOT_MNT="$1"
SCRIPT_DIR="$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)"
PATCH_DIR="${SCRIPT_DIR}/../patches"

if [ ! -d "${ROOT_MNT}/usr/sbin" ] || [ ! -f "${ROOT_MNT}/etc/lsb-release" ]; then
  echo "错误: ${ROOT_MNT} 看起来不是有效的 ChromeOS ROOT 分区挂载点" >&2
  exit 1
fi

echo "[1/2] 写入 cros_config_setup 补丁（crosid 未知时回退到 CONFIG_INDEX=6 / wormdingler）..."
if [ -f "${ROOT_MNT}/usr/sbin/cros_config_setup" ] && [ ! -f "${ROOT_MNT}/usr/sbin/cros_config_setup.orig" ]; then
  cp -a "${ROOT_MNT}/usr/sbin/cros_config_setup" "${ROOT_MNT}/usr/sbin/cros_config_setup.orig"
fi
cp "${PATCH_DIR}/cros_config_setup" "${ROOT_MNT}/usr/sbin/cros_config_setup"
chmod 0755 "${ROOT_MNT}/usr/sbin/cros_config_setup"
if command -v chcon >/dev/null 2>&1 && [ -f "${ROOT_MNT}/usr/sbin/cros_config_setup.orig" ]; then
  chcon --reference="${ROOT_MNT}/usr/sbin/cros_config_setup.orig" "${ROOT_MNT}/usr/sbin/cros_config_setup" 2>/dev/null || true
fi

echo "[2/2] 禁用 chromeos-firmwareupdate（严防误刷 wormdingler BIOS/EC 导致 mrbland 变砖）..."
if [ -f "${ROOT_MNT}/usr/sbin/chromeos-firmwareupdate" ] && [ ! -f "${ROOT_MNT}/usr/sbin/chromeos-firmwareupdate.disabled" ]; then
  mv "${ROOT_MNT}/usr/sbin/chromeos-firmwareupdate" "${ROOT_MNT}/usr/sbin/chromeos-firmwareupdate.disabled"
fi
cp "${PATCH_DIR}/chromeos-firmwareupdate" "${ROOT_MNT}/usr/sbin/chromeos-firmwareupdate"
chmod 0755 "${ROOT_MNT}/usr/sbin/chromeos-firmwareupdate"
if command -v chcon >/dev/null 2>&1 && [ -f "${ROOT_MNT}/usr/sbin/chromeos-firmwareupdate.disabled" ]; then
  chcon --reference="${ROOT_MNT}/usr/sbin/chromeos-firmwareupdate.disabled" "${ROOT_MNT}/usr/sbin/chromeos-firmwareupdate" 2>/dev/null || true
fi

sync
echo "补丁写入完成！请确认在目标系统的 /mnt/stateful_partition/etc/lsb-release 中也设置了防 OTA 锁："
echo "  CHROMEOS_RELEASE_VERSION=99999.9.9"
