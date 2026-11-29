#!/bin/sh
# 对已挂载的 ChromeOS ROOT 分区打入 mrbland 必需的安全与硬件配置补丁
# 同时完整保留原文件的 SELinux security.selinux 扩展属性（兼容 Ubuntu CI 与 ChromeOS 本机执行）
#
# 用法：sudo sh scripts/patch_rootfs.sh <ROOT挂载目录>
# 示例：sudo sh scripts/patch_rootfs.sh /mnt/target_root

set -eu

if [ "$#" -ne 1 ]; then
  echo "用法: $0 <已挂载的 ROOT 分区路径>" >&2
  exit 1
fi

ROOT_MNT="$1"
SCRIPT_DIR="$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)"

if [ -d "${SCRIPT_DIR}/patches" ]; then
  PATCH_DIR="${SCRIPT_DIR}/patches"
elif [ -d "${SCRIPT_DIR}/../patches" ]; then
  PATCH_DIR="${SCRIPT_DIR}/../patches"
else
  echo "错误: 找不到 patches 目录" >&2
  exit 1
fi

if [ ! -d "${ROOT_MNT}/usr/sbin" ] || [ ! -f "${ROOT_MNT}/etc/lsb-release" ]; then
  echo "错误: ${ROOT_MNT} 看起来不是有效的 ChromeOS ROOT 分区挂载点" >&2
  exit 1
fi

echo "[1/3] 写入 cros_config_setup 补丁（crosid 未知时安全回退到 CONFIG_INDEX=6 / wormdingler）..."
TARGET_CFG="${ROOT_MNT}/usr/sbin/cros_config_setup"
if [ -f "${TARGET_CFG}" ] && [ ! -f "${TARGET_CFG}.orig" ]; then
  cp -a "${TARGET_CFG}" "${TARGET_CFG}.orig"
fi
# 采用原地覆写 (cat >) 保留原 inode 与 security.selinux 扩展属性
cat "${PATCH_DIR}/cros_config_setup" > "${TARGET_CFG}"
chmod 0755 "${TARGET_CFG}"
if command -v getfattr >/dev/null 2>&1; then
  echo "      cros_config_setup selinux: $(getfattr --only-values -n security.selinux "${TARGET_CFG}" 2>/dev/null || echo '(none)')"
fi

echo "[2/3] 禁用 chromeos-firmwareupdate（严防误刷 wormdingler BIOS/EC 导致 mrbland 变砖）..."
TARGET_FW="${ROOT_MNT}/usr/sbin/chromeos-firmwareupdate"
if [ -f "${TARGET_FW}" ] && [ ! -f "${TARGET_FW}.disabled" ]; then
  cp -a "${TARGET_FW}" "${TARGET_FW}.disabled"
fi
cat "${PATCH_DIR}/chromeos-firmwareupdate" > "${TARGET_FW}"
chmod 0755 "${TARGET_FW}"
if command -v getfattr >/dev/null 2>&1; then
  echo "      chromeos-firmwareupdate selinux: $(getfattr --only-values -n security.selinux "${TARGET_FW}" 2>/dev/null || echo '(none)')"
fi

echo "[3/3] 预装 /usr/share/mrbland 工具集（eMMC 安装 / Linux DLC 安装 / PIN 修复 / U 盘扩容）..."
MRBLAND_DIR="${ROOT_MNT}/usr/share/mrbland"
mkdir -p "${MRBLAND_DIR}/patches"
cp "${PATCH_DIR}/cros_config_setup" "${MRBLAND_DIR}/patches/"
cp "${PATCH_DIR}/chromeos-firmwareupdate" "${MRBLAND_DIR}/patches/"
cp "${PATCH_DIR}/lsb-release-ota-lock" "${MRBLAND_DIR}/patches/"

for s in patch_rootfs.sh install_to_emmc_slot_a.sh install_from_running_usb.sh install_linux_dlc.sh fix_pin_sync.sh expand_usb_state.sh; do
  if [ -f "${SCRIPT_DIR}/${s}" ]; then
    cp "${SCRIPT_DIR}/${s}" "${MRBLAND_DIR}/${s}"
    chmod 0755 "${MRBLAND_DIR}/${s}"
  fi
done

# 为新增目录与脚本设置与 /usr/share 一致的 security.selinux xattr（如 u:object_r:cros_system_file:s0）
if command -v getfattr >/dev/null 2>&1 && command -v setfattr >/dev/null 2>&1; then
  SYS_CTX="$(getfattr --only-values -n security.selinux "${ROOT_MNT}/usr/share" 2>/dev/null || true)"
  if [ -n "${SYS_CTX}" ]; then
    find "${MRBLAND_DIR}" -exec setfattr -n security.selinux -v "${SYS_CTX}" {} + 2>/dev/null || true
    echo "      /usr/share/mrbland selinux: ${SYS_CTX}"
  fi
elif command -v chcon >/dev/null 2>&1; then
  chcon -R --reference="${ROOT_MNT}/usr/share" "${MRBLAND_DIR}" 2>/dev/null || true
fi

sync
echo "RootFS 补丁与工具集写入完成！"
