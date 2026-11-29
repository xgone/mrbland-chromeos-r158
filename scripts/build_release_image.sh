#!/usr/bin/env bash
# 在 Linux (含 GitHub Actions ubuntu-latest) 上全自动构建纯净、全补丁、开箱即用的
# Lenovo 10e Gen 2 (mrbland) ChromeOS 可启动 USB 完整镜像与独立内核产物。
#
# 用法：
#   sudo bash scripts/build_release_image.sh \
#     --zip <strongbad_recovery.bin.zip> \
#     --version <16868.24.0> \
#     --milestone <158> \
#     --out <输出目录>

set -euo pipefail

ZIP_PATH=""
OS_VERSION=""
MILESTONE=""
OUT_DIR="./release-out"
WORK_DIR="./work-build"
SKU="1536"
STATE_SIZE_MB="2048"

while [ "$#" -gt 0 ]; do
  case "$1" in
    --zip) ZIP_PATH="$2"; shift 2 ;;
    --version) OS_VERSION="$2"; shift 2 ;;
    --milestone) MILESTONE="$2"; shift 2 ;;
    --out) OUT_DIR="$2"; shift 2 ;;
    --work) WORK_DIR="$2"; shift 2 ;;
    --sku) SKU="$2"; shift 2 ;;
    --state-mb) STATE_SIZE_MB="$2"; shift 2 ;;
    *) echo "未知参数: $1" >&2; exit 1 ;;
  esac
done

if [ -z "${ZIP_PATH}" ] || [ ! -f "${ZIP_PATH}" ]; then
  echo "错误: 请通过 --zip 指定有效的官方 strongbad 恢复包 (.zip)" >&2
  exit 1
fi
if [ -z "${OS_VERSION}" ] || [ -z "${MILESTONE}" ]; then
  echo "错误: 请指定 --version 与 --milestone" >&2
  exit 1
fi

SCRIPT_DIR="$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)"
REPO_ROOT="$(CDPATH= cd -- "${SCRIPT_DIR}/.." && pwd)"
mkdir -p "${OUT_DIR}" "${WORK_DIR}"

TAG_VER="R${MILESTONE}-${OS_VERSION}"
LOOP_DEV=""
ROOT_MNT="${WORK_DIR}/mnt_root"
STATE_MNT="${WORK_DIR}/mnt_state"

cleanup() {
  set +e
  mountpoint -q "${ROOT_MNT}" 2>/dev/null && umount "${ROOT_MNT}"
  mountpoint -q "${STATE_MNT}" 2>/dev/null && umount "${STATE_MNT}"
  if [ -n "${LOOP_DEV}" ] && [ -b "${LOOP_DEV}" ]; then
    losetup -d "${LOOP_DEV}" 2>/dev/null || true
  fi
}
trap cleanup EXIT

echo "============================================================"
echo "构建 mrbland ChromeOS ${TAG_VER} 完整发布镜像"
echo "============================================================"

# 1. 解压官方恢复包 .bin
echo "[1/7] 正在解压官方恢复镜像..."
BIN_NAME="$(unzip -Z1 "${ZIP_PATH}" | grep -i '\.bin$' | head -n 1)"
if [ -z "${BIN_NAME}" ]; then
  echo "错误: ZIP 中未找到 .bin 文件" >&2
  exit 1
fi
RAW_IMG="${WORK_DIR}/mrbland_chromeos_${TAG_VER}_usb.img"
unzip -p "${ZIP_PATH}" "${BIN_NAME}" > "${RAW_IMG}"
ls -lh "${RAW_IMG}"

# 2. 构建并三重验签 mrbland 自定义内核与 DTB（直接从解压后的 .bin 提取，速度极快）
echo "[2/7] 正在构建 mrbland 自定义内核与设备树 (SKU ${SKU})..."
KERN_OUT_DIR="${WORK_DIR}/kern_out"
python3 "${SCRIPT_DIR}/build_mrbland_kernel.py" \
  --recovery "${RAW_IMG}" \
  --devkeys "${WORK_DIR}/devkeys" \
  --sku "${SKU}" \
  --out "${KERN_OUT_DIR}"

KERN_IMG="${KERN_OUT_DIR}/mrbland_r158_kern_noverity.img"
DTB_IMG="${KERN_OUT_DIR}/mrbland_r158.dtb"
DTS_IMG="${KERN_OUT_DIR}/mrbland_r158.dts"

# 复制独立内核与 DTB 到发布目录（按当前版本号规范命名）
cp "${KERN_IMG}" "${OUT_DIR}/mrbland_chromeos_${TAG_VER}_kern_noverity.img"
cp "${DTB_IMG}"  "${OUT_DIR}/mrbland_chromeos_${TAG_VER}.dtb"
cp "${DTS_IMG}"  "${OUT_DIR}/mrbland_chromeos_${TAG_VER}.dts"

# 3. 扩容镜像尾部，为 STATE (p1) 分配 2GB 空间（99.9% 为零字节，xz 压缩后不足 200KB）
#    避免官方恢复包仅 9.3MB STATE 导致 USB 首次开机空间不足或 self_repair 卡死
echo "[3/7] 正在调整尾部 STATE 分区至 ${STATE_SIZE_MB} MB 并修复 GPT..."
STATE_START_SEC="$(cgpt show -i 1 -b "${RAW_IMG}")"
STATE_SECTORS=$((STATE_SIZE_MB * 2048))
# 末尾预留 2048 扇区（1MB）给备份 GPT
NEW_TOTAL_SECTORS=$((STATE_START_SEC + STATE_SECTORS + 2048))
NEW_TOTAL_BYTES=$((NEW_TOTAL_SECTORS * 512))
truncate -s "${NEW_TOTAL_BYTES}" "${RAW_IMG}"

sgdisk -e "${RAW_IMG}" >/dev/null
cgpt add -i 1 -b "${STATE_START_SEC}" -s "${STATE_SECTORS}" "${RAW_IMG}"
# 确保 KERN-A (p2) 为最高启动优先级，便于写盘后 Ctrl+U 直接引导
cgpt add -i 2 -P 15 -T 15 -S 1 "${RAW_IMG}"
cgpt show "${RAW_IMG}"

# 4. 挂载 loop 设备，写入已签名的 mrbland 内核到 KERN-A (p2) 与 KERN-B (p4)
echo "[4/7] 正在写入自定义内核到 KERN-A 与 KERN-B（并清零未使用空间优化压缩率）..."
LOOP_DEV="$(losetup --find --show --partscan "${RAW_IMG}")"
echo "      loop 设备: ${LOOP_DEV}"
partprobe "${LOOP_DEV}" 2>/dev/null || true
sleep 1

# 清零 p2 (512MB) 与 p4 (32MB) 后写入 14.3MB 内核，可让 xz 压缩节省 ~500MB
dd if=/dev/zero of="${LOOP_DEV}p2" bs=4M status=none || true
dd if="${KERN_IMG}" of="${LOOP_DEV}p2" bs=4M conv=fsync status=none

dd if=/dev/zero of="${LOOP_DEV}p4" bs=4M status=none || true
dd if="${KERN_IMG}" of="${LOOP_DEV}p4" bs=4M conv=fsync status=none

# 5. 挂载 ROOT-A (p3) 打入全部 mrbland 补丁并内置实用工具脚本
echo "[5/7] 正在为 ROOT-A (p3) 打入安全与硬件配置补丁..."
# 官方恢复镜像的 ext4 ROOT-A 在 superblock 0x467 (s_feature_ro_compat 高字节) 设置了 0xff (RO_COMPAT_CHROMEOS)
# 需先清零该字节（与 ChromeOS make_dev_ssd enable_rw_mount 完全一致），再做 e2fsck 并以 rw 挂载
RO_BYTE="$(dd if="${LOOP_DEV}p3" bs=1 skip=$((0x464 + 3)) count=1 status=none | od -An -tx1 | tr -d ' \n')"
echo "      ROOT-A 原 ro_compat 高字节 (0x467): 0x${RO_BYTE}"
if [ "${RO_BYTE}" = "ff" ]; then
  printf '\x00' | dd of="${LOOP_DEV}p3" bs=1 seek=$((0x464 + 3)) count=1 conv=notrunc status=none
  echo "      已清除 ChromeOS 只读保护位 (0x467 -> 0x00)"
fi
e2fsck -f -y "${LOOP_DEV}p3" || true
mkdir -p "${ROOT_MNT}"
mount -o rw "${LOOP_DEV}p3" "${ROOT_MNT}"

# 执行补丁脚本（保留 SELinux xattr + 预装 /usr/share/mrbland 工具集）
sh "${SCRIPT_DIR}/patch_rootfs.sh" "${ROOT_MNT}"

# 二次核对关键补丁内容
grep -q 'CONFIG_INDEX=6' "${ROOT_MNT}/usr/sbin/cros_config_setup"
grep -q 'MRBLAND SAFETY' "${ROOT_MNT}/usr/sbin/chromeos-firmwareupdate"
test -x "${ROOT_MNT}/usr/share/mrbland/install_from_running_usb.sh"
test -x "${ROOT_MNT}/usr/share/mrbland/install_linux_dlc.sh"
test -x "${ROOT_MNT}/usr/share/mrbland/fix_pin_sync.sh"

# 清零 ROOT-A 剩余空闲空间以最大化 xz 压缩比
echo "      正在清零 ROOT-A 空闲块以优化镜像体积..."
dd if=/dev/zero of="${ROOT_MNT}/.__zero_fill__" bs=4M status=none 2>/dev/null || true
rm -f "${ROOT_MNT}/.__zero_fill__"
sync
umount "${ROOT_MNT}"
e2fsck -f -y "${LOOP_DEV}p3" || true

# 6. 使用 ChromeOS 标准 ext4 特性格式化全新的 STATE (p1) 并预置防 OTA 锁
echo "[6/7] 正在格式化干净的 STATE (p1) 并预置防 OTA 锁 (99999.9.9)..."
mkfs.ext4 -F -q \
  -L H-STATE \
  -b 4096 \
  -I 256 \
  -O has_journal,ext_attr,resize_inode,dir_index,filetype,extent,64bit,flex_bg,encrypt,sparse_super,large_file,huge_file,dir_nlink,extra_isize,quota,metadata_csum,project,verity \
  "${LOOP_DEV}p1"

mkdir -p "${STATE_MNT}"
mount -o rw "${LOOP_DEV}p1" "${STATE_MNT}"
mkdir -p "${STATE_MNT}/etc"
cp "${REPO_ROOT}/patches/lsb-release-ota-lock" "${STATE_MNT}/etc/lsb-release"
chmod 0644 "${STATE_MNT}/etc/lsb-release"
echo "      STATE /etc/lsb-release: $(cat "${STATE_MNT}/etc/lsb-release")"
sync
umount "${STATE_MNT}"

# 释放 loop 设备
losetup -d "${LOOP_DEV}"
LOOP_DEV=""

# 7. 多线程 xz 压缩并生成校验清单
echo "[7/7] 正在使用 xz -T0 -6 压缩完整镜像..."
XZ_OUT="${OUT_DIR}/mrbland_chromeos_${TAG_VER}_usb.img.xz"
xz -T0 -6 -c "${RAW_IMG}" > "${XZ_OUT}"
rm -f "${RAW_IMG}"

XZ_SIZE="$(stat -c %s "${XZ_OUT}")"
echo "      压缩完成: ${XZ_OUT} ($((XZ_SIZE / 1024 / 1024)) MB)"

# GitHub Releases 单文件上限为 2 GiB (2147483648 字节)；若超出 1.95 GiB 自动分卷
MAX_BYTES=2093796556
if [ "${XZ_SIZE}" -gt "${MAX_BYTES}" ]; then
  echo "      镜像超过 1.95 GiB，自动分卷为 1.8 GiB 片段以适配 GitHub Releases 上限..."
  split -b 1800M -d -a 2 "${XZ_OUT}" "${XZ_OUT}.part"
  rm -f "${XZ_OUT}"
fi

(
  cd "${OUT_DIR}"
  sha256sum * > SHA256SUMS.txt
)

echo "============================================================"
echo "构建全部完成！输出产物列表："
ls -lh "${OUT_DIR}"
cat "${OUT_DIR}/SHA256SUMS.txt"
echo "============================================================"
