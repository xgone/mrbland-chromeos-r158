#!/bin/sh
# 在 Lenovo 10e Gen 2 (mrbland) 平板上，将 ChromeOS R158 安全写入内部 eMMC 的 A 槽位
# 同时完整保留内部 eMMC 的 B 槽位（原版 R105）作为免拆机回退方案！
#
# 前提条件：
#   1. 平板已开启开发者模式（Developer Mode）并已开启 dev_boot_signed_only=0
#   2. 建议先通过外接 U 盘 / USB SSD 验证 R158 启动与所有硬件正常，再执行本脚本刷入 eMMC
#   3. 准备好：
#      - mrbland_r158_kern_noverity.img（自定义签名且关闭 dm-verity 的 R158 内核）
#      - 官方 R158 ROOT-A 分区镜像文件（或已挂载/插在 USB 上的 R158 ROOT-A 块设备）
#
# 用法（在平板 VT2 终端或 SSH 中以 root 运行）：
#   sh scripts/install_to_emmc_slot_a.sh <mrbland_kern.img> <r158_root_a.img或块设备>

set -eu

export PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin

if [ "$(id -u)" -ne 0 ]; then
  echo "错误: 请使用 root 权限运行本脚本" >&2
  exit 1
fi

if [ "$#" -ne 2 ]; then
  echo "用法: $0 <mrbland_r158_kern_noverity.img> <R158_ROOT_A镜像文件或块设备>" >&2
  exit 1
fi

KERN_IMG="$1"
ROOT_SRC="$2"
SCRIPT_DIR="$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)"

if [ ! -f "${KERN_IMG}" ]; then
  echo "错误: 找不到内核文件: ${KERN_IMG}" >&2
  exit 1
fi

if [ ! -e "${ROOT_SRC}" ]; then
  echo "错误: 找不到 ROOT-A 源镜像/设备: ${ROOT_SRC}" >&2
  exit 1
fi

# 1. 校验是否为 mrbland 硬件
HWID="$(crossystem hwid 2>/dev/null || true)"
echo "检测到设备 HWID: ${HWID}"
case "${HWID}" in
  MRBLAND*|mrbland*) ;;
  *)
    echo "警告: 当前设备 HWID 不是 MRBLAND，为防止刷错设备已中止！" >&2
    exit 1
    ;;
esac

# 2. 自动识别内部 eMMC 设备（排除 USB 启动盘）
EMMC_DEV=""
for d in /dev/mmcblk0 /dev/mmcblk1; do
  if [ -b "${d}" ] && [ -b "${d}p2" ] && [ -b "${d}p3" ] && [ -b "${d}p4" ] && [ -b "${d}p5" ]; then
    EMMC_DEV="${d}"
    break
  fi
done

if [ -z "${EMMC_DEV}" ]; then
  echo "错误: 未找到带有 ChromeOS A/B 分区表的内部 eMMC 设备" >&2
  exit 1
fi

CUR_ROOT="$(rootdev -s 2>/dev/null || true)"
echo "内部 eMMC 设备: ${EMMC_DEV}"
echo "当前正在运行的根分区: ${CUR_ROOT}"

if [ "${CUR_ROOT}" = "${EMMC_DEV}p3" ]; then
  echo "错误: 当前正运行在内部 eMMC A 槽位 (${EMMC_DEV}p3)，不能覆盖正在运行的根分区！" >&2
  echo "请先从 B 槽位或外接 USB 启动后再刷写 A 槽位。" >&2
  exit 1
fi

echo ""
echo "================ 安全确认 ================"
echo "即将写入目标："
echo "  KERN-A -> ${EMMC_DEV}p2  (来源: ${KERN_IMG})"
echo "  ROOT-A -> ${EMMC_DEV}p3  (来源: ${ROOT_SRC})"
echo "将完整保留："
echo "  KERN-B (${EMMC_DEV}p4) 与 ROOT-B (${EMMC_DEV}p5) 保持不动！"
echo "=========================================="
printf "确认继续请输入 YES: "
read -r CONFIRM
if [ "${CONFIRM}" != "YES" ]; then
  echo "已取消操作。"
  exit 0
fi

# 3. 写入 KERN-A 与 ROOT-A
echo "[1/5] 正在写入 KERN-A (${EMMC_DEV}p2)..."
dd if="${KERN_IMG}" of="${EMMC_DEV}p2" bs=4M conv=fsync status=progress

echo "[2/5] 正在写入 ROOT-A (${EMMC_DEV}p3)..."
dd if="${ROOT_SRC}" of="${EMMC_DEV}p3" bs=4M conv=fsync status=progress

# 4. 挂载 ROOT-A 并打入安全补丁
echo "[3/5] 正在挂载 ${EMMC_DEV}p3 并写入 mrbland 补丁..."
MNT_DIR="/tmp/mrbland_root_a_mnt"
mkdir -p "${MNT_DIR}"
/bin/mount -o rw "${EMMC_DEV}p3" "${MNT_DIR}"
sh "${SCRIPT_DIR}/patch_rootfs.sh" "${MNT_DIR}"
/bin/umount "${MNT_DIR}"
rmdir "${MNT_DIR}" || true

# 5. 设置防 OTA 锁（避免系统后台自动下载覆盖自定义内核）
echo "[4/5] 正在写入防 OTA 锁到内部 eMMC STATE 分区..."
STATE_MNT="/tmp/mrbland_state_mnt"
mkdir -p "${STATE_MNT}"
if /bin/mount "${EMMC_DEV}p1" "${STATE_MNT}" 2>/dev/null; then
  mkdir -p "${STATE_MNT}/etc"
  printf 'CHROMEOS_RELEASE_VERSION=99999.9.9\n' > "${STATE_MNT}/etc/lsb-release"
  sync
  /bin/umount "${STATE_MNT}"
elif [ -d /mnt/stateful_partition/etc ]; then
  printf 'CHROMEOS_RELEASE_VERSION=99999.9.9\n' > /mnt/stateful_partition/etc/lsb-release
  sync
fi
rmdir "${STATE_MNT}" 2>/dev/null || true

# 6. 配置 A 槽位为高优先级试启动（tries=1, successful=0；启动失败会自动回退 B 槽位！）
echo "[5/5] 正在配置 GPT 启动优先级（优先试启动 A 槽位，失败自动回退 B 槽位）..."
crossystem dev_boot_signed_only=0
cgpt add -i 2 -P 2 -T 1 -S 0 "${EMMC_DEV}"
cgpt add -i 4 -P 1 -T 0 -S 1 "${EMMC_DEV}"
sync

echo ""
echo "安装完成！当前分区启动属性："
cgpt show "${EMMC_DEV}" -i 2
cgpt show "${EMMC_DEV}" -i 4
echo ""
echo "下一步："
echo "  1. 拔掉外接 U 盘并重启（reboot）。"
echo "  2. 成功进入 ChromeOS R158 桌面后，打开 VT2/SSH 执行以下命令将 A 槽位标记为永久成功："
echo "       sudo cgpt add -i 2 -P 2 -T 0 -S 1 ${EMMC_DEV}"
echo "  3. 若需回退原版 B 槽位，只需执行："
echo "       sudo cgpt add -i 4 -P 3 -T 0 -S 1 ${EMMC_DEV} && sudo reboot"
