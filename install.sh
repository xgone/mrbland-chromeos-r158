#!/bin/bash
# Lenovo 10e Chromebook Gen 2 (mrbland) — 独立一键安装「平行更新」OTA 工具
# 适用于原厂 ChromeOS R105 及任意版本（无需关闭 dm-verity、无需电脑、无需 U 盘）
#
# 一键执行：
#   原厂 R105（桌面 Ctrl + Alt + T 打开 Crosh -> 输入 shell）：
#     国内高速（腾讯 CNB）：curl -fsSL https://cnb.cool/mrbland-ota/releases/-/git/raw/main/install.sh | sudo bash
#     海外备用（GitHub）  ：curl -fsSL https://raw.githubusercontent.com/xgone/mrbland-chromeos-r158/main/install.sh | sudo bash
#   ChromeOS R117+（按 Ctrl + Alt + 刷新键/F2 进 VT2，登录 root 后去掉 sudo 执行）

set -euo pipefail

export PATH=/usr/sbin:/usr/bin:/sbin:/bin:/usr/local/sbin:/usr/local/bin

CNB_REPO="${CNB_REPO:-mrbland-ota/releases}"
GH_REPO="${GH_REPO:-xgone/mrbland-chromeos-r158}"
INSTALL_DIR="/usr/local/bin"

if [ "$(id -u)" -ne 0 ]; then
  echo "错误: 请使用 root 权限运行本脚本（R105 在 Crosh shell 中加 sudo bash；R117+ 在 VT2 登录 root 后执行）" >&2
  exit 1
fi

HWID="$(crossystem hwid 2>/dev/null || true)"
case "${HWID}" in
  MRBLAND*|mrbland*) ;;
  *)
    echo "错误: 检测到当前设备 HWID (${HWID}) 不是 MRBLAND，为防止刷错设备已中止！" >&2
    exit 1
    ;;
esac

mkdir -p "${INSTALL_DIR}" /usr/local/tmp

fetch_with_fallback() {
  local dst="$1"
  local url1="$2"
  local url2="$3"
  if curl -fsSL --connect-timeout 10 --retry 3 -o "${dst}.tmp" "${url1}" 2>/dev/null; then
    mv "${dst}.tmp" "${dst}"
    return 0
  fi
  echo "      主源不可达，切换备用源下载..."
  if curl -fsSL --connect-timeout 15 --retry 3 -o "${dst}.tmp" "${url2}"; then
    mv "${dst}.tmp" "${dst}"
    return 0
  fi
  rm -f "${dst}.tmp"
  return 1
}

echo "============================================================"
echo "  mrbland「平行更新」独立 OTA 工具安装器"
echo "============================================================"

# 1. 下载独立命令行更新工具 mrbland-update 到可写可执行的 /usr/local/bin/
echo "[1/3] 正在安装命令行更新工具 (/usr/local/bin/mrbland-update)..."
fetch_with_fallback \
  "${INSTALL_DIR}/mrbland-update" \
  "https://cnb.cool/${CNB_REPO}/-/git/raw/main/scripts/mrbland-update" \
  "https://raw.githubusercontent.com/${GH_REPO}/main/scripts/mrbland-update"
chmod 0755 "${INSTALL_DIR}/mrbland-update"

# 2. 获取最新 Release 标签并下载独立 ARM64 图形界面二进制 mrbland-updater-ui
echo "[2/3] 正在获取最新版本并安装图形化「平行更新」服务..."
UI_INSTALLED=0
if [ -x /usr/sbin/mrbland-updater-ui ] && curl -fsS --max-time 2 http://127.0.0.1:13580/api/status >/dev/null 2>&1; then
  echo "      检测到系统已内置并正在运行 mrbland-updater-ui，跳过重复下载。"
  UI_INSTALLED=1
else
  LATEST_TAG=""
  MF_JSON="$(curl -fsSL --connect-timeout 10 --max-time 15 "https://cnb.cool/${CNB_REPO}/-/git/raw/main/stable/ota-manifest.json" 2>/dev/null || true)"
  if [ -n "${MF_JSON}" ]; then
    LATEST_TAG="$(printf '%s' "${MF_JSON}" | jq -r '.tag // empty' 2>/dev/null || true)"
  fi
  if [ -z "${LATEST_TAG}" ]; then
    LATEST_TAG="$(curl -fsSL --connect-timeout 12 --max-time 20 "https://api.github.com/repos/${GH_REPO}/releases/latest" 2>/dev/null | jq -r '.tag_name // empty' 2>/dev/null || true)"
  fi

  if [ -n "${LATEST_TAG}" ]; then
    echo "      最新版本: ${LATEST_TAG}，正在下载 mrbland-updater-ui-linux-arm64..."
    if fetch_with_fallback \
      "${INSTALL_DIR}/mrbland-updater-ui" \
      "https://cnb.cool/${CNB_REPO}/-/releases/download/${LATEST_TAG}/mrbland-updater-ui-linux-arm64" \
      "https://github.com/${GH_REPO}/releases/download/${LATEST_TAG}/mrbland-updater-ui-linux-arm64"; then
      chmod 0755 "${INSTALL_DIR}/mrbland-updater-ui"
      UI_INSTALLED=1
    else
      echo "      提示: 未能下载独立图形界面（不影响命令行 mrbland-update 使用）。"
    fi
  fi
fi

# 3. 如图形服务未运行则后台拉起（仅监听本机 127.0.0.1:13580）
echo "[3/3] 检查本机「平行更新」图形服务状态..."
if [ "${UI_INSTALLED}" -eq 1 ]; then
  if ! curl -fsS --max-time 2 http://127.0.0.1:13580/api/status >/dev/null 2>&1; then
    nohup "${INSTALL_DIR}/mrbland-updater-ui" --listen 127.0.0.1:13580 </dev/null >/usr/local/tmp/mrbland-updater-ui.log 2>&1 &
    disown 2>/dev/null || true
    sleep 1
  fi
  if curl -fsS --max-time 3 http://127.0.0.1:13580/api/status >/dev/null 2>&1; then
    echo "      「平行更新」图形界面已就绪: http://127.0.0.1:13580"
  fi
fi

echo ""
echo "============================================================"
echo "安装完成！现在可以选择以下任一方式直接在线升级到最新 ChromeOS："
echo ""
echo "  方式 A（图形界面，推荐）："
echo "    用 Chrome 打开: http://127.0.0.1:13580"
echo "    （若在 VT2 黑屏终端中，按 Ctrl + Alt + ← (返回/F1) 切回桌面）"
echo "    点击「检查平行更新」→「下载并安装」，完成后点「立即重启」即可。"
echo ""
echo "  方式 B（当前终端直接升级）："
echo "    执行: sudo mrbland-update"
echo ""
echo "  安全保障：升级只写入空闲备用槽位，原厂 R105 与个人数据完全不动；"
echo "            重启进入新版后，应用启动器会自动永久自带「平行更新」图标！"
echo "============================================================"
