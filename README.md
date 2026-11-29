# Lenovo 10e Chromebook Gen 2 (`mrbland`) — ChromeOS R158 适配方案

本项目为 **Lenovo 10e Chromebook Gen 2 工程机（板级代号 `mrbland`）** 提供升级至最新 **ChromeOS R158（`16868.24.0`，Linux `6.6.147`）** 的完整内核构建工具、设备树（DTB/DTS）、RootFS 安全补丁以及无损双槽位安装指南。

> **免责声明**：刷写系统分区与内核具有一定风险，请务必提前备份个人数据，并严格遵循文中的安全步骤（特别是**保留原版 B 槽位**与**禁用固件更新**）。本项目与 Google、Lenovo 无关，仅供技术交流与老设备维护使用。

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
| 目标系统 | ChromeOS **R158** (`strongbad-release/R158-16868.24.0`, Linux `6.6.147-aarch64`) |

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

## 3. 仓库目录结构

```text
mrbland-chromeos-r158/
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
│   └── lsb-release-ota-lock               # 防 OTA 锁配置模板
└── scripts/                               # 构建与安装脚本
    ├── build_mrbland_kernel.py            # 从官方 strongbad 恢复包一键构建内核与 DTB
    ├── patch_rootfs.sh                    # 对目标 ROOT 分区应用安全补丁
    ├── install_to_emmc_slot_a.sh          # 将 R158 安全刷入内部 eMMC A 槽位（保留 B 槽位原系统）
    └── download_baguette.py               # 可选：多线程高速下载 Linux (Baguette) 官方镜像
```

> **说明**：为遵循 GitHub 单文件体积限制与版权规范，本仓库不包含数 GB 大小的 Google 官方完整恢复镜像 `.bin/.zip`，请按下方步骤自行从 Google 官方渠道下载对应版本的 `strongbad` 恢复包。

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

### 第二步：（强烈推荐）先用外接 U 盘 / USB SSD 试跑验证
建议先把官方恢复 `.bin` 写入一块高速 U 盘或 USB SSD，然后替换其中的内核并打补丁，验证硬件全部正常后再刷入内部 eMMC：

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
3. 重启平板，在开发者启动界面按 **`Ctrl + U`** 从外接 USB 启动，检查屏幕、触控、声音、Wi-Fi、蓝牙是否一切正常。

### 第三步：无损刷入内部 eMMC A 槽位（完整保留 B 槽位原版 R105）

> **前提确认**：如果平板当前原版 R105 运行在 **A 槽位**，建议先从外接 USB 启动 R158（或确保原版系统位于 B 槽位 `/dev/mmcblk*p4` + `p5`）。

1. 从已验证可用的 USB R158 系统启动，进入 VT2 终端或 SSH（`root` 身份）。
2. 确认外接 USB 的 `ROOT-A` 设备（例如 `/dev/sda3`），执行本仓库自带的安全安装脚本：
   ```sh
   sh scripts/install_to_emmc_slot_a.sh prebuilt/mrbland_r158_kern_noverity.img /dev/sda3
   ```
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

## 7. 常见问题与进阶配置（FAQ）

### Q1. 开启「Linux 开发环境」一直提示下载失败？
有两个常见原因，按顺序处理即可解决：

**1）防 OTA 锁导致无法下载 `termina-dlc` / `termina-tools-dlc`**
由于设置了 `CHROMEOS_RELEASE_VERSION=99999.9.9`，`dlcservice` 向 Google 请求不到对应版本的 DLC。只需在平板 `root` 终端中短暂移走锁文件、安装完两个 DLC 后立即恢复即可：

```sh
# 临时解除版本号伪装
mv /mnt/stateful_partition/etc/lsb-release /mnt/stateful_partition/etc/lsb-release.lockbak
initctl restart update-engine
sleep 2

# 安装 Linux 虚拟机所需的两个官方 DLC
dlcservice_util --install --id=termina-dlc
dlcservice_util --install --id=termina-tools-dlc

# 务必立即恢复防 OTA 锁！
mv /mnt/stateful_partition/etc/lsb-release.lockbak /mnt/stateful_partition/etc/lsb-release
initctl restart update-engine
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

在平板 `root` 终端中备份移除旧缓存并重启后即可恢复正常：
```sh
mv /home/.shadow/low_entropy_creds /home/.shadow/low_entropy_creds.bak
reboot
```
重启重新登录后，`cryptohomed` 会自动重建与 Cr50 同步的 PinWeaver 缓存，之后即可正常设置 PIN 码。

### Q3. 为什么不能直接在线系统更新（OTA）？
Google 官方 OTA 下发的是未包含 `mrbland` 设备树的标准 `strongbad` 内核，并会恢复 `dm-verity` 与 `chromeos-firmwareupdate`。如需升级到更新版本，请下载新版 `strongbad` 官方恢复包，重新运行 `scripts/build_mrbland_kernel.py` 生成新内核后再手动更新。

---

## 8. 开源协议

本项目自研脚本与文档采用 [MIT License](LICENSE) 开源；ChromiumOS 官方组件与公开 `devkeys` 归原项目作者与 Google LLC 所有。
