# Lenovo 10e Chromebook Gen 2 (`mrbland`) — ChromeOS 持续更新方案

[![Latest Release](https://img.shields.io/github/v/release/xgone/mrbland-chromeos-r158?label=Latest%20Release)](https://github.com/xgone/mrbland-chromeos-r158/releases/latest)
[![Build Status](https://img.shields.io/github/actions/workflow/status/xgone/mrbland-chromeos-r158/build-release.yml?branch=main&label=Build)](https://github.com/xgone/mrbland-chromeos-r158/actions/workflows/build-release.yml)

为 **Lenovo 10e Chromebook Gen 2 工程机（`mrbland` / SC7180）** 自动追踪 Google 官方最新 `strongbad` ChromeOS（R158+），动态注入专属设备树并完成 vboot2 签名与安全补丁。**原厂 R105 无需电脑、无需 U 盘，一行命令即可在线 A/B 升级**，升级后开机自动内置 **「平行更新」** 桌面应用，后续更新全程触屏完成。

> **风险提示**：请提前备份个人数据。本方案仅写入空闲槽位并禁用官方固件刷写，但仍请保留原厂备用槽位以便异常自动回滚。

---

## 1. 一键在线 OTA 升级（推荐 · 免电脑免 U 盘）

适用于 **原厂 ChromeOS R105** 及任意已开启开发者模式的 `mrbland` 平板（无需关闭 `dm-verity`）。

### 第一步：安装独立「平行更新」工具

平板联网后，在桌面按 **`Ctrl + Alt + T`** 打开浏览器内置终端（Crosh），输入 **`shell`** 回车，然后直接复制粘贴执行以下任一行命令：

```bash
# 国内高速（腾讯 CNB，免代理直连推荐）
curl -fsSL https://cnb.cool/mrbland-ota/releases/-/git/raw/main/install.sh | sudo bash

# 海外备用（GitHub）
curl -fsSL https://raw.githubusercontent.com/xgone/mrbland-chromeos-r158/main/install.sh | sudo bash
```

> **提示**：原厂 R105 支持在桌面 Crosh 的 `shell` 中直接使用 `sudo`，无需切黑屏且可直接复制粘贴。  
> 如已在 **ChromeOS R117+**（系统已禁用 Crosh 内 `sudo`）或无法进入桌面，请改按 **`Ctrl + Alt + ↻ (刷新键 / 外接键盘 F2)`** 进入 VT2 终端（切回桌面按 `Ctrl + Alt + ← (返回键 / F1)`），输入 `root` 回车登录后去掉 `sudo` 执行上述命令。

### 第二步：执行升级（图形 / 命令行任选）
- **图形界面（推荐）**：直接在 Chrome 新开标签页打开 **`http://127.0.0.1:13580`** → 点击 **「检查平行更新」** → **「下载并安装」** → 完成后点 **「立即重启」**。
- **命令行直接升**：在当前终端直接执行：
  ```bash
  sudo mrbland-update
  # 完成后执行 sudo reboot 重启
  ```

> **安全与后续更新**：
> - 本次升级只写入空闲备用槽位，**原厂系统与个人数据完全不动**；若新系统启动异常，长按电源重启会自动回滚。
> - 重启进入新版后，应用启动器已**永久自带「平行更新」图标**，以后无需再输任何命令或网址。

### 常用命令行选项
```bash
sudo mrbland-update --check          # 仅检查最新版本，不下载
sudo mrbland-update --source cnb     # 强制使用腾讯 CNB 国内源（默认 auto：CNB 优先，GitHub 兜底）
sudo mrbland-update --source github  # 强制使用 GitHub 源
sudo mrbland-update --beta           # 切换并升级到 Beta 通道
sudo mrbland-update --tag R158-16868.24.0  # 指定安装特定版本
```

---

## 2. 双源下载与独立产物

GitHub Actions 每周一、周四自动检测 Google 官方新版本构建发布，并同步镜像至国内腾讯 CNB：

- **国内高速镜像（腾讯 CNB，免代理直连）**：https://cnb.cool/mrbland-ota/releases/-/releases
- **GitHub 最新稳定版**：https://github.com/xgone/mrbland-chromeos-r158/releases/latest
- **GitHub 全部版本与 Beta 通道**：https://github.com/xgone/mrbland-chromeos-r158/releases

| 产物 | 用途 |
| :--- | :--- |
| `install.sh` | 一键安装脚本（自动部署 `mrbland-update` + 图形服务到 `/usr/local/bin/`） |
| `mrbland-updater-ui-linux-arm64` | 独立 ARM64 图形化「平行更新」单文件二进制（零依赖，仅监听 `127.0.0.1:13580`） |
| `scripts/mrbland-update` | 独立命令行 A/B 热更新脚本（支持 CNB 128 MB 分片断点续传 + SHA256 校验） |
| `mrbland_chromeos_Rxxx_ota_rootfs.img.zst` + `kern_noverity.img` | 在线 OTA 更新包（由工具自动下载校验，一般无需手动下载） |
| `mrbland_chromeos_Rxxx_usb.img.xz` | 完整 U 盘启动镜像（用于离线刷机或救砖） |
| `mrbland_chromeos_Rxxx.dtb` / `.dts` | 编译后的 `mrbland` 设备树二进制与可读源码 |

---

## 3. 硬件支持状态

适配目标：**Lenovo 10e Chromebook Gen 2**（`mrbland` / Qualcomm SC7180 / 8 GB + 64 GB / AUO `B101UAN08.3` / Goodix `GT7375P`）。

- **已实机验证正常**：屏幕显示与背光、触控屏与 USI 1.0 手写笔、扬声器与麦克风、Wi-Fi（`GO_MRBLAND` 校准）与蓝牙、电源/音量实体键、单 USB-C 充电与数据、Android 子系统（ARCVM）、Linux 开发环境（Crostini / Baguette）。
- **核心内置修复**：动态修补 `wormdingler-sku0` DTB 解决黑屏、`cros_config_setup` 自动回退 `CONFIG_INDEX=6`、安全禁用 `chromeos-firmwareupdate`、预置防官方 OTA 锁（`99999.9.9`）、`mrbland-stylus-fix` 自动修正 Goodix GT7375P 工程机固件 USI 1.0 压感笔 HID 描述符偏移与右侧断触问题。

---

## 4. U 盘完整镜像刷机（备用 / 救砖）

如果平板无法联网、系统已损坏或希望先用 U 盘体验，可使用完整镜像：

1. 从 Release 下载 `mrbland_chromeos_Rxxx_usb.img.xz`，解压后用 Rufus / BalenaEtcher 写入 >= 8 GB U 盘。
2. 在开发者模式平板的终端执行一次开启 U 盘引导（原厂 R105 可在 `Ctrl + Alt + T` → `shell` 执行；R117+ 按 `Ctrl + Alt + ↻ (刷新/F2)` 进 VT2 登录 `root` 执行）：
   ```bash
   sudo crossystem dev_boot_usb=1 dev_boot_signed_only=0
   ```
3. 插入 U 盘重启，在开发者警告界面按 **`Ctrl + U`** 即可从 U 盘启动。
4. 如需将当前 U 盘系统无损安装到内部 eMMC A 槽位（保留 B 槽位原厂系统），按 **`Ctrl + Alt + ↻ (刷新/F2)`** 进入 VT2 登录 `root` 执行：
   ```bash
   sh /usr/share/mrbland/install_from_running_usb.sh
   ```

---

## 5. 常见问题与维护工具

以下操作均可直接在桌面 **「平行更新」→「维护工具」** 中一键点击完成，也可在 VT2 终端执行：

- **开启 Linux 开发环境（Crostini）失败**：防 OTA 锁会拦截 Google 官方 DLC 下载，执行以下脚本会自动临时解锁、拉取 `termina-dlc` 并立即恢复锁：
  ```bash
  sudo sh /usr/share/mrbland/install_linux_dlc.sh
  ```
- **设置 PIN 码提示“内部错误”**：跨版本后 PinWeaver 凭证树可能不同步，执行重置后重新设置 PIN 即可：
  ```bash
  sudo sh /usr/share/mrbland/fix_pin_sync.sh
  ```
- **手动切换 / 回退回原厂槽位（如 Slot B）**：
  ```bash
  sudo cgpt add -i 4 -P 3 -T 0 -S 1 /dev/mmcblk1 && sudo reboot
  ```
- **保留自定义系统修改跨 OTA 不丢失**：将自定义 shell 钩子放到 `/mnt/stateful_partition/etc/mrbland-ota-hooks.d/*.sh`，`mrbland-update` 写入新槽位后会自动调用（传入目标 RootFS 挂载路径作为 `$1`）。

---

## 6. 安全红线与自行构建

- **严禁运行官方 `chromeos-firmwareupdate`**：其他 `strongbad` 机型的 BIOS/EC 会导致 `mrbland` 变砖（本镜像已禁用）。
- **保留防官方 OTA 锁**：请勿删除 `/mnt/stateful_partition/etc/lsb-release` 中的 `CHROMEOS_RELEASE_VERSION=99999.9.9`，避免官方静默更新覆盖自定义内核。
- **本地从官方恢复包重新构建内核与 DTB**（纯 Python，支持 Windows / Linux / macOS）：
  ```bash
  pip install -r requirements.txt
  python scripts/build_mrbland_kernel.py --recovery <strongbad_recovery.bin.zip> --out ./out
  ```

## License

[MIT License](LICENSE)
