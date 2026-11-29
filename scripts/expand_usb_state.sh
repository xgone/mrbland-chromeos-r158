#!/bin/sh
# 可选脚本：如果你希望长期从大容量 U 盘 / USB SSD 直接运行 ChromeOS，
# 运行本脚本可将外接盘末尾的 STATE 分区 (p1) 无损扩容至整个 U 盘剩余容量。
#
# 用法（从 U 盘启动后，在 VT2 / SSH 中以 root 运行）：
#   sh /usr/share/mrbland/expand_usb_state.sh

set -eu
export PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin

if [ "$(id -u)" -ne 0 ]; then
  echo "错误: 请使用 root 权限运行本脚本" >&2
  exit 1
fi

CUR_ROOT="$(rootdev -s 2>/dev/null || true)"
case "${CUR_ROOT}" in
  /dev/sd*3)
    USB_DEV="${CUR_ROOT%3}"
    STATE_PART="${USB_DEV}1"
    ;;
  /dev/nvme*p3)
    USB_DEV="${CUR_ROOT%p3}"
    STATE_PART="${USB_DEV}p1"
    ;;
  *)
    echo "错误: 本脚本仅适用于从外接 USB 盘启动时使用（当前根分区: ${CUR_ROOT}）" >&2
    exit 1
    ;;
esac

echo "目标外接盘: ${USB_DEV}，STATE 分区: ${STATE_PART}"
echo "修复备份 GPT 表头并将 p1 (STATE) 扩展至磁盘末尾..."
sgdisk -e "${USB_DEV}" 2>/dev/null || cgpt repair "${USB_DEV}"

START_SEC="$(cgpt show -i 1 -b "${USB_DEV}")"
TOTAL_SEC="$(blockdev --getsz "${USB_DEV}")"
# 预留末尾 64 扇区给备份 GPT 表
NEW_SIZE=$((TOTAL_SEC - START_SEC - 64))
CUR_SIZE="$(cgpt show -i 1 -s "${USB_DEV}")"

if [ "${NEW_SIZE}" -le "${CUR_SIZE}" ]; then
  echo "STATE 分区已是最大容量，无需扩容。"
  exit 0
fi

cgpt add -i 1 -b "${START_SEC}" -s "${NEW_SIZE}" "${USB_DEV}"
partx -u "${USB_DEV}" 2>/dev/null || partprobe "${USB_DEV}" 2>/dev/null || true
resize2fs "${STATE_PART}"
df -h /mnt/stateful_partition
echo "STATE 分区扩容完成！"
