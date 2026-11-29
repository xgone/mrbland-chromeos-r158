#!/bin/sh
# 从已通过 Ctrl+U 启动的 mrbland R158 U 盘中，一键安全安装到内部 eMMC A 槽位
# 完整保留内部 eMMC 的 B 槽位（原版 R105）作为免拆机后备！
#
# 用法（从本仓库发布版 U 盘启动后，按 Ctrl+Alt+F2 进入 VT2，以 root 运行）：
#   sh /usr/share/mrbland/install_from_running_usb.sh

set -eu
export PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin

if [ "$(id -u)" -ne 0 ]; then
  echo "错误: 请使用 root 权限运行本脚本" >&2
  exit 1
fi

CUR_ROOT="$(rootdev -s 2>/dev/null || true)"
case "${CUR_ROOT}" in
  /dev/sd*3|/dev/nvme*p3) ;;
  /dev/mmcblk*)
    echo "错误: 当前已运行在内部 eMMC (${CUR_ROOT}) 上，无需重复执行本脚本。" >&2
    exit 1
    ;;
  *)
    echo "错误: 无法识别当前外接启动根分区 (${CUR_ROOT})。" >&2
    exit 1
    ;;
esac

# 从 CUR_ROOT 推导外接盘基设备及 KERN-B (32MB, p4)
case "${CUR_ROOT}" in
  /dev/sd*3)
    USB_BASE="${CUR_ROOT%3}"
    USB_KERN="${USB_BASE}4"
    USB_ROOT="${USB_BASE}3"
    ;;
  /dev/nvme*p3)
    USB_BASE="${CUR_ROOT%p3}"
    USB_KERN="${USB_BASE}p4"
    USB_ROOT="${USB_BASE}p3"
    ;;
esac

if [ ! -b "${USB_KERN}" ] || [ ! -b "${USB_ROOT}" ]; then
  echo "错误: 未找到外接启动盘分区 ${USB_KERN} 或 ${USB_ROOT}" >&2
  exit 1
fi

echo "检测到当前 U 盘源分区："
echo "  内核源 (32MB KERN-B): ${USB_KERN}"
echo "  系统源 (ROOT-A):      ${USB_ROOT}"

TMP_KERN="/tmp/mrbland_usb_kern.img"
echo "正在读取当前 U 盘已验证的自定义内核..."
dd if="${USB_KERN}" of="${TMP_KERN}" bs=1M count=32 status=none

SCRIPT_DIR="$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)"
exec sh "${SCRIPT_DIR}/install_to_emmc_slot_a.sh" "${TMP_KERN}" "${USB_ROOT}"
