# Lenovo 10e Chromebook Gen 2 (`mrbland`) — ChromeOS 最新版自动适配方案

[![Latest Release](https://img.shields.io/github/v/release/xgone/mrbland-chromeos-r158?label=Latest%20Release)](https://github.com/xgone/mrbland-chromeos-r158/releases/latest)
[![Build Status](https://github.com/xgone/mrbland-chromeos-r158/actions/workflows/build-release.yml/badge.svg)](https://github.com/xgone/mrbland-chromeos-r158/actions/workflows/build-release.yml)

本项目为 **Lenovo 10e Chromebook Gen 2 工程机（板级代号 `mrbland`）** 提供**持续跟进 Google 官方最新 ChromeOS（R158 及后续 R159、R160+ 等新版本）** 的全自动适配方案，包含：
- **GitHub Actions 自动追踪与发布**：每周自动检测 Google 官方 `strongbad` 最新 Stable 恢复镜像，自动完成 DTB 动态修补、vboot2 签名、RootFS 补丁、防 OTA 锁预置，并同步发布**首次刷机完整镜像**与**免 U 盘在线 OTA 更新包**；
- **开机自带「平行更新」图形化应用 + 命令行热更新**：通过 ChromeOS 原生预装 Web 应用机制（`/usr/share/google-chrome/extensions/web_apps/`），首次开机登录系统后应用启动器里**自动带有「平行更新」独立窗口图标**，无需手动输入地址或安装 PWA，全程触屏即可检查更新、下载校验、写入备用槽位并重启（不清空个人数据、异常自动回滚、不破坏 Linux DLC）；也支持终端一行 `sudo mrbland-update`；
- **零隐私、全补丁、免折腾**：直接下载 Release 镜像写盘即可 `Ctrl + U` 启动，并内置一键无损刷入内部 eMMC A 槽位、一键装 Linux 虚拟机 DLC、一键修 PIN 码同步工具；
- **完整可复现源码**：提供纯 Python 构建脚本与明文补丁，方便自行构建或二次定制。

> **免责声明**：刷写系统分区与内核具有一定风险，请务必提前备份个人数据，并严格遵循文中的安全步骤（特别是**保留原版 B 槽位**与**禁用固件更新**）。本项目与 Google、Lenovo 无关，仅供技术交流与老设备维护使用。

---

## 📦 构建包下载位置（持续更新 · 国内/海外双源同步）

- **国内高速镜像（腾讯 CNB，免代理直连推荐）**：https://cnb.cool/mrbland-ota/releases/-/releases
- **GitHub 最新稳定版**：https://github.com/xgone/mrbland-chromeos-r158/releases/latest
- **GitHub 全部历史版本与 Beta 通道**：https://github.com/xgone/mrbland-chromeos-r158/releases
- **自动构建流水线记录**：https://github.com/xgone/mrbland-chromeos-r158/actions/workflows/build-release.yml

每个 Release 版本均包含以下文件（附带 `SHA256SUMS.txt` 校验清单）：

| Release 附件 | 说明 | 适用人群 |
| :--- | :--- | :--- |
| `mrbland_chromeos_Rxxx_usb.img.xz` | **首次刷机完整镜像**（已集成自定义内核、RootFS 全补丁、2 GB `STATE` 防 OTA 锁、`mrbland-update` 及 `/usr/share/mrbland/` 工具集） | **首次安装用户（推荐）**：解压后写 U 盘启动或一键刷入 eMMC |
| `mrbland_chromeos_Rxxx_ota_rootfs.img.zst` + `ota-manifest.json` | **免 U 盘在线 OTA 更新包**（`zstd` 高速解压格式 + SHA256 清单） | **已安装本仓库系统的老用户**：由平板内 `sudo mrbland-update` 自动拉取并校验，无需手动下载 |
| `mrbland_chromeos_Rxxx_kern_noverity.img` | 独立签名内核（已注入 `mrbland` DTB 并关闭 `dm-verity`） | `mrbland-update` 自动拉取，或供仅需替换内核分区的进阶用户 |
| `mrbland_chromeos_Rxxx.dtb` / `.dts` | 编译好的设备树二进制与可读源码 | 开发者参考与移植 |
| `SHA256SUMS.txt` | 所有发布产物的 SHA256 校验值 | 下载完整性核验 |

---

## 1. 适用硬件与测试状态

### 目标设备规格
| 项目 | 规格 |
| :--- | :--- |
| 设备型号 | Lenovo 10e Chromebook Gen 2（工程样机） |
| 板级代号 / 平台 | `mrbland`（Qualcomm SC7180 / `trogdor` / `strongbad` 家族） |
| 典型 HWID | `MRBLAND TEST xxxx`（可通过 `crossystem hwid` 查看） |
| 内存 / 存储 | 8 GB RAM / 64 GB eMMC |
| 屏幕面板 | AUO `B101UAN08.3`（10.1 英寸） |
| 触控芯片 | Goodix `GT7375P`（I2C 地址 `0x5d`，支持 USI 1.0 手写笔） |
| 支持系统版本 | **持续跟进官方 `strongbad` 最新版**（首发实机验证基线：ChromeOS **R158** `16868.24.0` / Linux `6.6.147-aarch64`） |

### 实机验证清单
- [x] 显示输出（AUO `B101UAN08.3` 面板正常点亮与背光调节）
- [x] 触控屏与 USI 1.0 手写笔（`goodix,gt7375p`）
- [x] 扬声器音频与麦克风
- [x] Wi-Fi（使用 `GO_MRBLAND` 校准参数）与蓝牙
- [x] 电源键与音量实体按键（`gpio-keys`）
- [x] 单 USB-C 充电与数据传输
- [x] Android 子系统（ARCVM / Android 13）
- [x] Linux 开发环境（Crostini / Baguette Debian ARM64）

---

## 2. 为什么官方升级会黑屏？

`mrbland` 属于未正式大规模量产的 `strongbad` 工程机，其出厂系统多停留在 ChromeOS R105 左右。直接刷入新版官方 `strongbad` 恢复镜像会遇到三个问题：

1. **缺少设备树（DTB）导致开机黑屏**：Google 在较新的 `strongbad` 内核中移除了 `mrbland` 设备树，引导程序 Depthcharge 找不到匹配 `google,mrbland-sku1536` 的 FIT 配置而无法引导内核。
2. **缺少 ChromeOS Config 导致设备配置异常**：新版 `strongbad` 的 `crosid` 无法识别 `mrbland`，导致 `/usr/sbin/cros_config_setup` 获取 `CONFIG_INDEX=unknown` 而挂载配置失败，引发音频、触控或界面异常。
3. **固件误刷风险**：`strongbad` 恢复包内包含其它量产机型（如 `wormdingler`）的固件更新程序，若误触发会覆盖 `mrbland` 专属 BIOS/EC。

### 本项目的解决思路
- **动态设备树补丁**：从官方 R158 内核 FIT 中提取硬件最接近的 `google,wormdingler-sku0` DTB，精准修改 8 处硬件节点（型号/兼容字符串、AUO 面板、Goodix `gt7375p@5d` 触控与复位引脚、`gpio-keys`、单 Type-C、移除 `cbas` 与多余热敏电阻、`GO_MRBLAND` Wi-Fi 校准），重新按原版 LZ4 帧参数压缩并注入 FIT。
- **纯 Python vboot2 签名**：去掉 `dm-verity`（将 `root=/dev/dm-0` 替换为 `root=PARTUUID=%U/PARTNROFF=1`），使用 ChromiumOS 官方公开 `devkeys` 完成 RSA2048-SHA256 三重签名与校验，**无需 Linux 宿主机、WSL 或 Docker**。
- **RootFS 安全补丁**：修补 `/usr/sbin/cros_config_setup`（未知设备安全回退到 `CONFIG_INDEX=6` / `wormdingler`），并彻底禁用 `/usr/sbin/chromeos-firmwareupdate`。
- **防 OTA 覆盖锁**：在 `/mnt/stateful_partition/etc/lsb-release` 中设置 `CHROMEOS_RELEASE_VERSION=99999.9.9`，防止后台静默 OTA 覆盖自定义内核。

---

## 3. 仓库目录结构与自动构建流水线

本项目已配置 **GitHub Actions 自动构建与发布流水线**（`.github/workflows/build-release.yml`）：
- 每周一与周四自动检查 Google 官方 `strongbad` 最新 `STABLE` 恢复镜像（`recovery2.json`）；
- 一旦 Google 发布新版本（如 R158 更新、R159、R160...），流水线会自动下载官方镜像、动态生成并验签 `mrbland` 内核/DTB、打入全部实机修复补丁、预置防 OTA 锁与 `/usr/share/mrbland/` 一键工具集，并自动发布到本仓库的 **Releases** 页面；
- 也支持在 GitHub Actions 页面手动触发（可选 `STABLE` 或 `BETA` 通道）。

```text
mrbland-chromeos-r158/
├── .github/workflows/
│   └── build-release.yml                  # 自动跟踪 Google strongbad 新版本并打包发布 Release
├── README.md                              # 本说明文档
├── LICENSE                                # MIT 开源协议
├── requirements.txt                       # Python 构建依赖 (fdt, lz4, cryptography)
├── prebuilt/                              # 已验证的 R158 (16868.24.0 / Linux 6.6.147) 预构建产物
│   ├── mrbland_r158.dtb                   # 编译好的 mrbland 设备树二进制
│   ├── mrbland_r158.dts                   # 反编译的可读设备树源码（便于审阅与移植）
│   └── mrbland_r158_kern_noverity.img     # 已用 devkeys 签名并关闭 dm-verity 的 R158 内核
├── patches/                               # RootFS 与系统安全补丁文件
│   ├── cros_config_setup                  # 设备配置安全回退脚本
│   ├── chromeos-firmwareupdate            # 固件更新禁用保护脚本
│   ├── lsb-release-ota-lock               # 防 OTA 锁配置模板
│   ├── mrbland-mark-good.conf             # A/B 热更新开机自检自动确认 Upstart 服务
│   └── mrbland-updater-ui.conf            # 平行更新本机 Web 界面开机自启 Upstart 服务
├── updater-ui/                            # Go 零依赖「平行更新」图形界面源码（CI 自动交叉编译 ARM64）
│   ├── go.mod
│   ├── main.go                            # 仅监听 127.0.0.1:13580，带 Host/Origin/CSRF 保护与 SSE 日志流
│   └── web/                               # Material You 风格前端界面与 PWA 应用清单/图标
└── scripts/                               # 构建、打包与平板内置一键修复/热更新脚本
    ├── build_mrbland_kernel.py            # 从官方 strongbad 恢复包一键构建内核与 DTB
    ├── build_release_image.sh             # Linux 全自动打包 USB 完整镜像与 zstd OTA 包（CI 使用）
    ├── patch_rootfs.sh                    # 对目标 ROOT 分区应用安全补丁并内置 mrbland-update
    ├── mrbland-update                     # 免 U 盘 A/B 在线热更新工具（内置到 /usr/sbin/mrbland-update）
    ├── install_from_running_usb.sh        # 从运行中的发布版 U 盘一键无损安装到内部 eMMC A 槽位
    ├── install_to_emmc_slot_a.sh          # 将内核 + ROOT-A 安全刷入内部 eMMC A 槽位（保留 B 槽位）
    ├── install_linux_dlc.sh               # 一键临时解锁安装 Linux 虚拟机 DLC 并自动恢复防 OTA 锁
    ├── fix_pin_sync.sh                    # 一键修复跨版本/U 盘试启动后的 PIN 码“内部错误”
    ├── expand_usb_state.sh                # 一键将 U 盘 STATE 分区扩容至整盘容量
    └── download_baguette.py               # 可选：多线程高速下载 Linux (Baguette) 官方镜像
```

> **最快上手方式**：直接前往本仓库右侧 **[Releases](https://github.com/xgone/mrbland-chromeos-r158/releases)** 下载最新打包好的 `mrbland_chromeos_Rxxx_usb.img.xz`，解压写盘即可 `Ctrl + U` 开机，无需手动拆包打补丁！

---

## 4. 安全红线（操作前必读）

> [!CAUTION]
> 1. **绝对不要**在 `mrbland` 上重新启用或手动运行原版 `chromeos-firmwareupdate`，也不要刷入 `wormdingler` 或其它 `strongbad` 机型的 BIOS/EC！
> 2. **保留原版系统在 B 槽位**：刷写内部 eMMC 时仅写入 **A 槽位（`KERN-A` + `ROOT-A`）**，严禁格式化或覆盖 B 槽位（`KERN-B` + `ROOT-B`）。这样即使启动失败，ChromeOS 引导程序也会自动回退到原版 R105。
> 3. **保持防 OTA 锁**：平时务必保留 `/mnt/stateful_partition/etc/lsb-release` 中的 `CHROMEOS_RELEASE_VERSION=99999.9.9`，仅在安装官方 DLC 时短暂解除并在完成后立即恢复。

---

## 5. 获取官方恢复镜像与自行构建内核（可选）

如果你直接使用 `prebuilt/mrbland_r158_kern_noverity.img`，仍需要下载对应的官方 `strongbad` R158 恢复镜像来提取 **ROOT-A** 系统分区。

### 5.1 下载官方 `strongbad` R158 恢复镜像
从 [Chromium Dash — Serving Builds (strongbad)](https://chromiumdash.appspot.com/serving-builds?deviceCategory=ChromeOS) 或官方恢复清单下载对应版本的 `strongbad` 恢复镜像，例如：
- `chromeos_16868.24.0_strongbad_recovery_stable-channel_StrongbadMPKeys-v13.bin.zip`

### 5.2 使用纯 Python 脚本自行构建内核（支持 Windows / macOS / Linux）
如果你希望自己复现构建，或尝试适配更新的 `strongbad` 版本（如 R159+）：

```bash
pip install -r requirements.txt

python scripts/build_mrbland_kernel.py \
  --recovery /path/to/chromeos_16868.24.0_strongbad_recovery_stable-channel_StrongbadMPKeys-v13.bin.zip \
  --out ./build
```

脚本会自动：
1. 从恢复包解析 GPT 并提取官方内核；
2. 动态查找 `google,wormdingler-sku0` DTB 并生成 `mrbland` 设备树；
3. 压缩注入 FIT、移除 `dm-verity` 启动参数；
4. 拉取 ChromiumOS 公开 `devkeys` 完成签名与三重校验，在 `./build/` 生成 `mrbland_r158_kern_noverity.img` 与 `mrbland_r158.dtb`。

---

## 6. 安装步骤

### 第一步：在平板上开启开发者模式与启动开关
1. 将平板切换至 **开发者模式（Developer Mode）**。
2. 进入系统后按 `Ctrl + Alt + → (F2)` 切到 VT2 终端（或通过 SSH 连接），使用 `root` 登录并执行：
   ```sh
   crossystem dev_boot_usb=1 dev_boot_signed_only=0
   ```
   - `dev_boot_signed_only=0` 允许加载使用公开 `devkeys` 签名的自定义内核；
   - `dev_boot_usb=1` 允许通过外接 U 盘 / USB SSD 先行试启动。

### 第二步：（强烈推荐）使用 Releases 开箱即用完整镜像从 U 盘启动测试

**方式 A（推荐，直接用 GitHub Releases 成品镜像）**：
1. 在本仓库 [Releases](https://github.com/xgone/mrbland-chromeos-r158/releases) 下载最新 `mrbland_chromeos_Rxxx_usb.img.xz` 并解压为 `.img`；
2. 使用 Rufus / BalenaEtcher 写入一块高速 U 盘或 USB SSD（>= 8 GB）；
3. 插到平板上重启，在开发者启动界面按 **`Ctrl + U`** 即可直接进入全新 ChromeOS（已内置全部补丁、防 OTA 锁、2 GB `STATE` 分区与 `/usr/share/mrbland/` 工具集）；
4. 测试屏幕、触控、声音、Wi-Fi、蓝牙全部正常后，直接执行**第三步**即可一键无损刷入内部 eMMC。

**方式 B（手动用官方恢复包自制 U 盘）**：
1. 将解压后的官方 `strongbad` `.bin` 镜像写入外接 U 盘 / SSD（可使用 Rufus、BalenaEtcher 或 `dd`）。
2. 将外接盘插到平板或 Linux 电脑上（假设设备为 `/dev/sda`）：
   - 将 `prebuilt/mrbland_r158_kern_noverity.img` 写入 `KERN-A`（`/dev/sda2`）与 `KERN-B`（`/dev/sda4`）：
     ```sh
     sudo dd if=prebuilt/mrbland_r158_kern_noverity.img of=/dev/sda2 bs=4M conv=fsync
     sudo dd if=prebuilt/mrbland_r158_kern_noverity.img of=/dev/sda4 bs=4M conv=fsync
     ```
   - 挂载 `ROOT-A`（`/dev/sda3`）并执行 RootFS 补丁脚本：
     ```sh
     sudo mkdir -p /mnt/usb_root
     sudo mount -o rw /dev/sda3 /mnt/usb_root
     sudo sh scripts/patch_rootfs.sh /mnt/usb_root
     sudo umount /mnt/usb_root
     ```
   - 在外接盘的 `STATE` 分区（`/dev/sda1`）写入防 OTA 锁（防止外接盘联网后自动 OTA）：
     ```sh
     sudo mkdir -p /mnt/usb_state
     sudo mount /dev/sda1 /mnt/usb_state
     sudo mkdir -p /mnt/usb_state/etc
     printf 'CHROMEOS_RELEASE_VERSION=99999.9.9\n' | sudo tee /mnt/usb_state/etc/lsb-release
     sudo umount /mnt/usb_state
     ```
3. 重启平板，在开发者启动界面按 **`Ctrl + U`** 从外接 USB 启动。

### 第三步：无损刷入内部 eMMC A 槽位（完整保留 B 槽位原版 R105）

> **前提确认**：确保原版系统位于内部 eMMC 的 B 槽位（`/dev/mmcblk*p4` + `p5`）。

1. 从已验证可用的 USB R158 系统启动，按 `Ctrl + Alt + → (F2)` 进入 VT2 终端（`root` 身份）。
2. 直接运行内置的一键安装脚本（无需手动指定路径）：
   ```sh
   sh /usr/share/mrbland/install_from_running_usb.sh
   ```
   （如使用自制 U 盘，也可手动运行 `sh scripts/install_to_emmc_slot_a.sh prebuilt/mrbland_r158_kern_noverity.img /dev/sda3`。）
   脚本会自动完成以下保护与写入动作：
   - 校验设备 HWID 为 `MRBLAND*`；
   - 自动识别内部 eMMC，禁止覆盖当前正在运行的根分区；
   - 仅写入内部 eMMC 的 `KERN-A`（p2）与 `ROOT-A`（p3），**完全不触碰 B 槽位（p4/p5）**；
   - 自动对内部 `ROOT-A` 打入 `cros_config_setup` 与禁用 `chromeos-firmwareupdate` 补丁；
   - 自动写入防 OTA 锁 `/mnt/stateful_partition/etc/lsb-release`；
   - 将 `KERN-A` 设为单次试启动（`priority=2 tries=1 successful=0`），若启动失败重启后会自动回退到 B 槽位！
3. 拔掉外接 USB 并执行 `reboot`。
4. 成功进入内部 eMMC 的 ChromeOS R158 桌面后，在 VT2/SSH 中执行以下命令将 A 槽位标记为永久有效（假设内部 eMMC 为 `/dev/mmcblk1`）：
   ```sh
   cgpt add -i 2 -P 2 -T 0 -S 1 /dev/mmcblk1
   ```

#### 如何随时回退到 B 槽位原版系统？
```sh
cgpt add -i 4 -P 3 -T 0 -S 1 /dev/mmcblk1
reboot
```

---

## 7. 图形化「平行更新」应用与命令行免 U 盘热更新

首次安装本仓库系统到内部 eMMC 后，以后 Google 发布新版 ChromeOS（R159、R160+），**完全不需要重新制作 U 盘、不需要切 VT2、也不需要外接键盘**。镜像已同时内置**图形化「平行更新」桌面应用**与**命令行 `mrbland-update`**，均直接对接本仓库的 GitHub Releases：

### 方式一：图形化「平行更新」应用（推荐，开机自带，全程触屏点击）
1. **免配置自动安装**：镜像已内置 ChromeOS 原生预装应用配置（`/usr/share/google-chrome/extensions/web_apps/mrbland_parallel_updater.json`），登录系统后直接在 **应用启动器（Launcher）** 中找到 **「平行更新」** 图标点开即用（无需手动输入 IP 地址或安装 PWA；也可随时在浏览器访问 `http://127.0.0.1:13580`）。
2. 后台守护进程 `mrbland-updater-ui` 由系统 Upstart 开机自启，仅监听本机回环地址并带 `Host` / `Origin` / `CSRF` 防护，外部网络无法访问。
3. 在界面中可直接操作：
   - **查看状态**：实时显示当前 ChromeOS 版本、Linux 内核、A/B 槽位各自的版本与启动属性、防官方 OTA 锁状态、数据分区剩余空间；
   - **检查并安装平行更新（支持 CNB / GitHub 双源自动切换）**：默认策略为 **「自动（优先腾讯 CNB 国内高速镜像，失败自动回退 GitHub）」**，国内用户免代理即可高速检查与下载；可选 `Stable / Beta` 通道，点击安装后页面实时展示下载进度条、SHA256 校验与写入日志，完成后点击 **「立即重启进入新系统」** 即可；
   - **系统维护工具卡片**：内置一键安装 Linux 虚拟机 DLC、一键手动切换 A/B 启动槽位、一键修复 PIN 码内部错误。

### 方式二：命令行热更新（SSH / VT2）
```sh
# 1. 仅检查是否有新版本（默认优先腾讯 CNB 国内源，失败自动回退 GitHub）
sudo mrbland-update --check

# 2. 一键下载、校验 SHA256 并写入备用槽位（A/B 交替无缝更新，个人数据不动）
sudo mrbland-update

# 3. 手动指定单一更新源（cnb / github / auto）
sudo mrbland-update --source cnb
sudo mrbland-update --source github --mirror https://gh-proxy.com/

# 4. 安装 Beta 通道或指定/回退到某个历史版本
sudo mrbland-update --beta
sudo mrbland-update --tag R158-16868.24.0
```

### 安全机制说明
- **零服务器依赖 & 不破坏官方 DLC**：完全保留 ChromeOS 原生 `update_engine` 密钥，不干扰 Linux `termina-dlc` 等官方组件下载。
- **A/B 自动回滚防变砖**：每次更新只写入**当前未运行的备用槽位**，写入前强制核对内核与 RootFS 的 SHA256；写完后将新槽位设为单次试启动（`priority=3 tries=1 successful=0`）。重启顺利到达登录界面后，内置的 `mrbland-mark-good` 服务会自动将其固化为永久成功；若新版本启动异常，长按电源重启会自动回滚回原槽位。
- **支持个人定制自动保留（钩子）**：如果你在 RootFS 中放了自定义服务（如自建 SSH / 守护进程），可在 `/mnt/stateful_partition/etc/mrbland-ota-hooks.d/` 下放置 `.sh` 脚本；`mrbland-update` 写入新 RootFS 后会自动挂载新槽位并执行这些脚本（参数 `$1` 为新槽位挂载路径）。

> **说明**：首次在内部 eMMC 上执行 A/B 热更新时，新版本会写入当前空闲的 **B 槽位**（覆盖早期的出厂 R105），同时当前稳定运行的 A 槽位（R158）将成为新的安全回退后备。执行前脚本会展示目标槽位原版本并要求输入 `YES` 确认。

---

## 8. 常见问题与进阶配置（FAQ）

### Q1. 开启「Linux 开发环境」一直提示下载失败？
有两个常见原因，按顺序处理即可解决：

**1）防 OTA 锁导致无法下载 `termina-dlc` / `termina-tools-dlc`**
由于设置了 `CHROMEOS_RELEASE_VERSION=99999.9.9`，`dlcservice` 向 Google 请求不到对应版本的 DLC。可直接运行镜像内置的一键脚本（使用 `trap` 保证无论中断还是完成都会自动恢复防 OTA 锁）：

```sh
sh /usr/share/mrbland/install_linux_dlc.sh
```

**2）弱网环境下 Baguette Debian 镜像（~297 MB）下载超时失败**
ChromeOS 158 默认使用无容器架构（Baguette），设置向导单线程下载容易中断。可在电脑上使用本仓库的 `scripts/download_baguette.py` 多线程下载并校验 SHA256，传入平板用户下载目录（`/home/user/<用户哈希>/MyFiles/Downloads/`），然后执行：

```sh
vmc create --vm-type BAGUETTE --source baguette_rootfs_arm64.img.zstd --size 10G termina
```

创建好 `termina` 磁盘后，再回到 **设置 → 开发者 → Linux 开发环境 → 安装**，向导会自动识别本地磁盘并直接跳过下载完成配置。

### Q2. 升级后设置锁屏 PIN 码提示“内部错误”？
如果在升级前曾从外接 U 盘试启动过新版 ChromeOS，Cr50 安全芯片中的 PinWeaver 哈希树可能会与内部 eMMC 上的 `/home/.shadow/low_entropy_creds` 缓存不同步（日志中可见 `kHashTreeOutOfSync`）。

> [!WARNING]
> 执行前请务必确认你当前的账号是通过 **Google 账号密码（`password.gaia`）** 登录的，而非仅靠本地 PIN 加密。

在平板 `root` 终端中运行镜像内置的一键修复脚本，完成后重新登录或重启即可恢复正常：
```sh
sh /usr/share/mrbland/fix_pin_sync.sh
```

### Q3. 为什么不能直接用「设置 → 关于 ChromeOS」在线更新？以后怎么升级？
Google 官方 OTA 下发的是未包含 `mrbland` 设备树的标准 `strongbad` 内核，并会恢复 `dm-verity` 与 `chromeos-firmwareupdate`；同时原生 `update_engine` 使用与官方 DLC（如 Linux `termina-dlc`）共用的 Google 签名公钥，强行替换公钥会导致所有官方 DLC 无法安装。

**正确升级方式**：本项目已通过 GitHub Actions 持续跟踪 Google 官方 `strongbad` 最新版本并自动发布 OTA 包。你只需在平板 VT2 / SSH 中执行一行：
```sh
sudo mrbland-update
```
即可完成全自动下载、SHA256 校验与 A/B 双槽位热更新，重启后进入新版 ChromeOS（个人数据与已安装的软件、Linux 容器均保存在 `STATE` 分区中，升级不会清空数据）。

---

## 9. 开源协议

本项目自研脚本与文档采用 [MIT License](LICENSE) 开源；ChromiumOS 官方组件与公开 `devkeys` 归原项目作者与 Google LLC 所有。
