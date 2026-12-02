#!/bin/sh
# 对已挂载的 ChromeOS ROOT 分区打入 mrbland 必需的安全与硬件配置补丁
# 同时内置 /usr/sbin/mrbland-update 在线热更新命令、/etc/init/mrbland-mark-good.conf 自动确认服务
# 以及 /usr/share/mrbland 工具集，并完整保留 SELinux security.selinux 扩展属性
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

set_selinux_ref() {
  ref="$1"
  target="$2"
  if command -v getfattr >/dev/null 2>&1 && command -v setfattr >/dev/null 2>&1; then
    ctx="$(getfattr --only-values -n security.selinux "${ref}" 2>/dev/null || true)"
    if [ -n "${ctx}" ]; then
      if [ -d "${target}" ]; then
        find "${target}" -exec setfattr -n security.selinux -v "${ctx}" {} + 2>/dev/null || true
      else
        setfattr -n security.selinux -v "${ctx}" "${target}" 2>/dev/null || true
      fi
    fi
  elif command -v chcon >/dev/null 2>&1; then
    chcon -R --reference="${ref}" "${target}" 2>/dev/null || true
  fi
}

echo "[1/4] 写入 cros_config_setup 补丁（crosid 未知时安全回退到 CONFIG_INDEX=6 / wormdingler）..."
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

echo "[2/4] 禁用 chromeos-firmwareupdate（严防误刷 wormdingler BIOS/EC 导致 mrbland 变砖）..."
TARGET_FW="${ROOT_MNT}/usr/sbin/chromeos-firmwareupdate"
if [ -f "${TARGET_FW}" ] && [ ! -f "${TARGET_FW}.disabled" ]; then
  cp -a "${TARGET_FW}" "${TARGET_FW}.disabled"
fi
cat "${PATCH_DIR}/chromeos-firmwareupdate" > "${TARGET_FW}"
chmod 0755 "${TARGET_FW}"
if command -v getfattr >/dev/null 2>&1; then
  echo "      chromeos-firmwareupdate selinux: $(getfattr --only-values -n security.selinux "${TARGET_FW}" 2>/dev/null || echo '(none)')"
fi

echo "[3/4] 内置 mrbland-update、平行更新界面守护进程与开机自动确认服务..."
if [ -f "${SCRIPT_DIR}/mrbland-update" ]; then
  cp "${SCRIPT_DIR}/mrbland-update" "${ROOT_MNT}/usr/sbin/mrbland-update"
  chmod 0755 "${ROOT_MNT}/usr/sbin/mrbland-update"
  set_selinux_ref "${TARGET_CFG}" "${ROOT_MNT}/usr/sbin/mrbland-update"
  if command -v getfattr >/dev/null 2>&1; then
    echo "      mrbland-update selinux: $(getfattr --only-values -n security.selinux "${ROOT_MNT}/usr/sbin/mrbland-update" 2>/dev/null || echo '(none)')"
  fi
fi

UI_BIN="${UPDATER_UI_BIN:-}"
if [ -z "${UI_BIN}" ] && [ -f "${SCRIPT_DIR}/../build/mrbland-updater-ui" ]; then
  UI_BIN="${SCRIPT_DIR}/../build/mrbland-updater-ui"
fi
if [ -n "${UI_BIN}" ] && [ -f "${UI_BIN}" ]; then
  cp "${UI_BIN}" "${ROOT_MNT}/usr/sbin/mrbland-updater-ui"
  chmod 0755 "${ROOT_MNT}/usr/sbin/mrbland-updater-ui"
  set_selinux_ref "${TARGET_CFG}" "${ROOT_MNT}/usr/sbin/mrbland-updater-ui"
  if command -v getfattr >/dev/null 2>&1; then
    echo "      mrbland-updater-ui selinux: $(getfattr --only-values -n security.selinux "${ROOT_MNT}/usr/sbin/mrbland-updater-ui" 2>/dev/null || echo '(none)')"
  fi
  if [ -f "${PATCH_DIR}/mrbland-updater-ui.conf" ] && [ -d "${ROOT_MNT}/etc/init" ]; then
    cp "${PATCH_DIR}/mrbland-updater-ui.conf" "${ROOT_MNT}/etc/init/mrbland-updater-ui.conf"
    chmod 0644 "${ROOT_MNT}/etc/init/mrbland-updater-ui.conf"
    if [ -f "${ROOT_MNT}/etc/init/boot-splash.conf" ]; then
      set_selinux_ref "${ROOT_MNT}/etc/init/boot-splash.conf" "${ROOT_MNT}/etc/init/mrbland-updater-ui.conf"
    fi
    if command -v getfattr >/dev/null 2>&1; then
      echo "      mrbland-updater-ui.conf selinux: $(getfattr --only-values -n security.selinux "${ROOT_MNT}/etc/init/mrbland-updater-ui.conf" 2>/dev/null || echo '(none)')"
    fi
  fi

  # 预装 ChromeOS 原生 Web 应用（离线清单），开机自动出现在桌面应用启动器，无需用户输入地址或手动装 PWA
  WEB_APPS_DIR="${ROOT_MNT}/usr/share/google-chrome/extensions/web_apps"
  ICON_SRC="${SCRIPT_DIR}/../updater-ui/web/icon-192.png"
  if [ ! -f "${ICON_SRC}" ] && [ -f "${PATCH_DIR}/mrbland_parallel_updater.png" ]; then
    ICON_SRC="${PATCH_DIR}/mrbland_parallel_updater.png"
  fi
  if [ -d "${WEB_APPS_DIR}" ] && [ -f "${PATCH_DIR}/mrbland_parallel_updater.json" ] && [ -f "${ICON_SRC}" ]; then
    cp "${PATCH_DIR}/mrbland_parallel_updater.json" "${WEB_APPS_DIR}/mrbland_parallel_updater.json"
    cp "${ICON_SRC}" "${WEB_APPS_DIR}/mrbland_parallel_updater.png"
    chmod 0644 "${WEB_APPS_DIR}/mrbland_parallel_updater.json" "${WEB_APPS_DIR}/mrbland_parallel_updater.png"
    if [ -f "${WEB_APPS_DIR}/keep.json" ]; then
      set_selinux_ref "${WEB_APPS_DIR}/keep.json" "${WEB_APPS_DIR}/mrbland_parallel_updater.json"
      set_selinux_ref "${WEB_APPS_DIR}/keep.json" "${WEB_APPS_DIR}/mrbland_parallel_updater.png"
    fi
    if command -v getfattr >/dev/null 2>&1; then
      echo "      preinstalled web_app selinux: $(getfattr --only-values -n security.selinux "${WEB_APPS_DIR}/mrbland_parallel_updater.json" 2>/dev/null || echo '(none)')"
    fi
  fi
fi

if [ -f "${PATCH_DIR}/mrbland-mark-good.conf" ] && [ -d "${ROOT_MNT}/etc/init" ]; then
  cp "${PATCH_DIR}/mrbland-mark-good.conf" "${ROOT_MNT}/etc/init/mrbland-mark-good.conf"
  chmod 0644 "${ROOT_MNT}/etc/init/mrbland-mark-good.conf"
  if [ -f "${ROOT_MNT}/etc/init/boot-splash.conf" ]; then
    set_selinux_ref "${ROOT_MNT}/etc/init/boot-splash.conf" "${ROOT_MNT}/etc/init/mrbland-mark-good.conf"
  fi
  if command -v getfattr >/dev/null 2>&1; then
    echo "      mrbland-mark-good.conf selinux: $(getfattr --only-values -n security.selinux "${ROOT_MNT}/etc/init/mrbland-mark-good.conf" 2>/dev/null || echo '(none)')"
  fi
fi

STYLUS_BIN="${STYLUS_FIX_BIN:-}"
if [ -z "${STYLUS_BIN}" ] && [ -f "${SCRIPT_DIR}/../build/mrbland-stylus-fix" ]; then
  STYLUS_BIN="${SCRIPT_DIR}/../build/mrbland-stylus-fix"
fi
if [ -n "${STYLUS_BIN}" ] && [ -f "${STYLUS_BIN}" ]; then
  cp "${STYLUS_BIN}" "${ROOT_MNT}/usr/sbin/mrbland-stylus-fix"
  chmod 0755 "${ROOT_MNT}/usr/sbin/mrbland-stylus-fix"
  set_selinux_ref "${TARGET_CFG}" "${ROOT_MNT}/usr/sbin/mrbland-stylus-fix"
  if command -v getfattr >/dev/null 2>&1; then
    echo "      mrbland-stylus-fix selinux: $(getfattr --only-values -n security.selinux "${ROOT_MNT}/usr/sbin/mrbland-stylus-fix" 2>/dev/null || echo '(none)')"
  fi
  if [ -f "${PATCH_DIR}/mrbland-stylus-fix.conf" ] && [ -d "${ROOT_MNT}/etc/init" ]; then
    cp "${PATCH_DIR}/mrbland-stylus-fix.conf" "${ROOT_MNT}/etc/init/mrbland-stylus-fix.conf"
    chmod 0644 "${ROOT_MNT}/etc/init/mrbland-stylus-fix.conf"
    if [ -f "${ROOT_MNT}/etc/init/boot-splash.conf" ]; then
      set_selinux_ref "${ROOT_MNT}/etc/init/boot-splash.conf" "${ROOT_MNT}/etc/init/mrbland-stylus-fix.conf"
    fi
    if command -v getfattr >/dev/null 2>&1; then
      echo "      mrbland-stylus-fix.conf selinux: $(getfattr --only-values -n security.selinux "${ROOT_MNT}/etc/init/mrbland-stylus-fix.conf" 2>/dev/null || echo '(none)')"
    fi
  fi
fi

echo "[4/4] 预装 /usr/share/mrbland 工具集（eMMC 安装 / Linux DLC 安装 / PIN 修复 / U 盘扩容）..."
MRBLAND_DIR="${ROOT_MNT}/usr/share/mrbland"
mkdir -p "${MRBLAND_DIR}/patches"
for pf in cros_config_setup chromeos-firmwareupdate lsb-release-ota-lock mrbland-mark-good.conf mrbland-updater-ui.conf mrbland-stylus-fix.conf; do
  if [ -f "${PATCH_DIR}/${pf}" ]; then
    cp "${PATCH_DIR}/${pf}" "${MRBLAND_DIR}/patches/${pf}"
  fi
done

for s in patch_rootfs.sh install_to_emmc_slot_a.sh install_from_running_usb.sh install_linux_dlc.sh fix_pin_sync.sh expand_usb_state.sh mrbland-update; do
  if [ -f "${SCRIPT_DIR}/${s}" ]; then
    cp "${SCRIPT_DIR}/${s}" "${MRBLAND_DIR}/${s}"
    chmod 0755 "${MRBLAND_DIR}/${s}"
  fi
done

set_selinux_ref "${ROOT_MNT}/usr/share" "${MRBLAND_DIR}"
if command -v getfattr >/dev/null 2>&1; then
  echo "      /usr/share/mrbland selinux: $(getfattr --only-values -n security.selinux "${MRBLAND_DIR}" 2>/dev/null || echo '(none)')"
fi

sync
echo "RootFS 补丁、mrbland-update 与工具集写入完成！"
