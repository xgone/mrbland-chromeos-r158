#!/usr/bin/env python3
"""
Lenovo 10e Chromebook Gen 2 (mrbland / sc7180-trogdor) ChromeOS R158+ 内核与 DTB 一键构建脚本

功能：
1. 从官方 strongbad 恢复镜像（.zip 或 .bin）解析 GPT 分区表，提取 KERN-B（或 KERN-A）分区；
   也可直接通过 --kern 传入已提取的官方内核分区文件。
2. 解包 FIT 镜像，自动定位 google,wormdingler-sku0 设备树并应用 mrbland 硬件补丁：
   - 根节点 model 与 compatible (google,mrbland-sku1536, qcom,sc7180)
   - 显示面板兼容字符串改为 auo,b101uan08.3
   - 触控屏由 hid-over-i2c@1 替换为 Goodix USI 触控芯片 goodix,gt7375p@5d（自动读取 phandle）
   - 开启 gpio-keys（电源/音量实体按键）
   - 移除 mrbland 不存在的第二 USB-C 口 (connector@1)、cbas 以及 wormdingler 温控节点
   - 将 Wi-Fi ath10k 校准变体改为 GO_MRBLAND
3. 按 Google 原版 LZ4 帧参数压缩并注入 FIT（自动分配新 fdt-N / conf-N 节点）。
4. 默认去掉 dm-verity（将 root=/dev/dm-0 改写为 root=PARTUUID=%U/PARTNROFF=1），
   以便后续对 ROOT 分区打 cros_config_setup 和禁用 chromeos-firmwareupdate 补丁。
5. 自动下载（或复用）ChromiumOS 官方公开 devkeys，使用纯 Python 完成 vboot2 三重签名与验签。

依赖：pip install -r requirements.txt  (fdt, lz4, cryptography)
"""

import argparse
import base64
import hashlib
import os
import re
import struct
import sys
import urllib.request
import zipfile

import fdt
import lz4.block
import lz4.frame
from cryptography.hazmat.primitives import hashes
from cryptography.hazmat.primitives.asymmetric import padding, rsa
from cryptography.hazmat.primitives.serialization import load_der_private_key

DEVKEYS_BASE_URL = (
    "https://chromium.googlesource.com/chromiumos/platform/vboot_reference/"
    "+/refs/heads/main/tests/devkeys/"
)
DEVKEY_FILES = [
    "kernel.keyblock",
    "kernel_data_key.vbprivk",
    "kernel_subkey.vbpubk",
]


def get_prop_bytes(node, prop_name):
    p = node.get_property(prop_name)
    if p is None:
        return None
    if isinstance(p, fdt.PropBytes):
        return bytes(p.data)
    if isinstance(p, fdt.PropWords):
        return b"".join(struct.pack(">I", x) for x in p.data)
    return bytes(p)


def decompress_lz4(raw):
    if raw[:4] == b"\x02\x21\x4c\x18":
        pos = 4
        out = bytearray()
        while pos + 4 <= len(raw):
            bsz = struct.unpack("<I", raw[pos : pos + 4])[0]
            pos += 4
            if bsz == 0 or pos + bsz > len(raw):
                break
            out.extend(
                lz4.block.decompress(raw[pos : pos + bsz], uncompressed_size=8 * 1024 * 1024)
            )
            pos += bsz
        return bytes(out)
    return lz4.frame.decompress(raw)


def parse_gpt_partitions(stream):
    """解析 GPT 分区表，返回 {分区名称: (起始字节偏移, 字节长度)}。"""
    stream.seek(512)
    hdr = stream.read(92)
    if hdr[:8] != b"EFI PART":
        raise ValueError("未找到有效的 GPT 分区表头 (EFI PART)")
    part_lba, num_parts, entry_size = struct.unpack("<QII", hdr[72:88])
    stream.seek(part_lba * 512)
    table = stream.read(num_parts * entry_size)
    parts = {}
    for i in range(num_parts):
        ent = table[i * entry_size : (i + 1) * entry_size]
        type_guid = ent[0:16]
        if type_guid == b"\x00" * 16:
            continue
        first_lba, last_lba = struct.unpack("<QQ", ent[32:48])
        name = ent[56:128].decode("utf-16-le", errors="ignore").rstrip("\x00")
        parts[name] = (first_lba * 512, (last_lba - first_lba + 1) * 512)
    return parts


def extract_kernel_from_recovery(recovery_path):
    """从官方恢复镜像 (.zip 或 .bin) 中提取 KERN-B（或 KERN-A）分区字节数据。"""
    if recovery_path.lower().endswith(".zip"):
        print(f"[1/5] 正在从 ZIP 压缩包读取恢复镜像: {recovery_path}")
        with zipfile.ZipFile(recovery_path, "r") as zf:
            bin_members = [m for m in zf.namelist() if m.lower().endswith(".bin")]
            if not bin_members:
                raise ValueError("ZIP 中未找到 .bin 恢复镜像文件")
            member = bin_members[0]
            print(f"      内部镜像文件: {member}")
            with zf.open(member, "r") as zstream:
                # 先读取前 1MB 解析 GPT 分区表
                head = zstream.read(1024 * 1024)
                import io

                parts = parse_gpt_partitions(io.BytesIO(head))
                target_part = "KERN-B" if "KERN-B" in parts else "KERN-A"
                off, sz = parts[target_part]
                print(
                    f"      定位到 {target_part}: offset=0x{off:x} ({off / 1024 / 1024:.1f} MB), "
                    f"size={sz / 1024 / 1024:.1f} MB，正在流式提取..."
                )
                if off + sz <= len(head):
                    return head[off : off + sz]
                # 流式跳过到目标分区起始偏移（兼容大偏移且内存占用极低）
                cur = len(head)
                while cur < off:
                    step = min(4 * 1024 * 1024, off - cur)
                    chunk = zstream.read(step)
                    if not chunk:
                        raise EOFError(f"流式读取在 offset={cur} 处意外结束")
                    cur += len(chunk)
                out = bytearray()
                while len(out) < sz:
                    chunk = zstream.read(min(4 * 1024 * 1024, sz - len(out)))
                    if not chunk:
                        raise EOFError(f"读取 {target_part} 数据不足 ({len(out)} < {sz})")
                    out.extend(chunk)
                return bytes(out)
    else:
        print(f"[1/5] 正在从恢复镜像读取内核分区: {recovery_path}")
        with open(recovery_path, "rb") as f:
            parts = parse_gpt_partitions(f)
            target_part = "KERN-B" if "KERN-B" in parts else "KERN-A"
            off, sz = parts[target_part]
            f.seek(off)
            data = f.read(sz)
            print(f"      已提取 {target_part}: offset=0x{off:x}, size={sz} bytes")
            return data


def build_mrbland_dtb(wormdingler_dtb_bytes, sku=1536):
    """基于官方 wormdingler-sku0 DTB 动态生成 mrbland DTB。"""
    wdt = fdt.parse_dtb(wormdingler_dtb_bytes)

    # 统计当前最大 phandle，以便为 ts-reset-l-state 分配不冲突的新 phandle
    max_ph = 0
    for _, _, props in wdt.walk():
        for p in props:
            if p.name in ("phandle", "linux,phandle") and isinstance(p, fdt.PropWords):
                max_ph = max(max_ph, p.data[0])

    # 1. 根节点型号与兼容标识
    wdt.set_property("model", "Google Mrbland rev1+ AUO panel board")
    wdt.set_property("compatible", [f"google,mrbland-sku{sku}", "qcom,sc7180"])

    # 2. AUO 10.1" 屏幕面板
    panel = wdt.get_node("/soc@0/display-subsystem@ae00000/dsi@ae94000/panel@0")
    assert panel is not None, "未找到 panel@0 节点"
    panel.set_property("compatible", "auo,b101uan08.3")

    # 3. 动态获取 tlmm、ts-int-l-state、vdd-supply 的 phandle，并为 ts-reset-l-state 分配 phandle
    pinctrl = wdt.get_node("/soc@0/pinctrl@3500000")
    assert pinctrl is not None, "未找到 pinctrl@3500000 (tlmm) 节点"
    tlmm_ph = pinctrl.get_property("phandle").data[0]

    ts_int = pinctrl.get_subnode("ts-int-l-state")
    assert ts_int is not None, "未找到 ts-int-l-state 节点"
    ts_int_ph = ts_int.get_property("phandle").data[0]

    ts_rst = pinctrl.get_subnode("ts-reset-l-state")
    assert ts_rst is not None, "未找到 ts-reset-l-state 节点"
    existing_rst_ph = ts_rst.get_property("phandle")
    if existing_rst_ph is not None and isinstance(existing_rst_ph, fdt.PropWords):
        ts_rst_ph = existing_rst_ph.data[0]
    else:
        ts_rst_ph = max_ph + 1
        ts_rst.set_property("phandle", ts_rst_ph)

    # 4. 替换触控屏节点为 Goodix GT7375P (USI 1.0) @ 0x5d
    i2c4 = wdt.get_node("/soc@0/geniqup@8c0000/i2c@890000")
    assert i2c4 is not None, "未找到 i2c@890000 节点"
    old_ts = i2c4.get_subnode("touchscreen@1")
    assert old_ts is not None, "未找到 wormdingler 原版 touchscreen@1 节点"
    vdd_ph = old_ts.get_property("vdd-supply").data[0]
    i2c4.remove_subnode("touchscreen@1")

    new_ts = fdt.Node("touchscreen@5d")
    new_ts.append(fdt.PropStrings("compatible", "goodix,gt7375p"))
    new_ts.append(fdt.PropWords("reg", 0x5D))
    new_ts.append(fdt.PropStrings("pinctrl-names", "default"))
    new_ts.append(fdt.PropWords("pinctrl-0", ts_int_ph, ts_rst_ph))
    new_ts.append(fdt.PropWords("interrupt-parent", tlmm_ph))
    new_ts.append(fdt.PropWords("interrupts", 9, 8))  # IRQ_TYPE_LEVEL_LOW
    new_ts.append(fdt.PropWords("reset-gpios", tlmm_ph, 8, 1))  # GPIO_ACTIVE_LOW
    new_ts.append(fdt.PropWords("vdd-supply", vdd_ph))
    i2c4.append(new_ts)

    # 5. 开启物理按键 (gpio-keys)
    gk = wdt.get_node("/gpio-keys")
    assert gk is not None, "未找到 /gpio-keys 节点"
    gk.set_property("status", "okay")

    # 6. 移除 mrbland 不具备的第二 Type-C 口与 cbas（翻盖磁传感器）
    typec = wdt.get_node("/soc@0/geniqup@ac0000/spi@a80000/ec@0/typec")
    assert typec is not None, "未找到 EC typec 节点"
    if typec.get_subnode("connector@1"):
        typec.remove_subnode("connector@1")

    ec0 = wdt.get_node("/soc@0/geniqup@ac0000/spi@a80000/ec@0")
    if ec0.get_subnode("cbas"):
        ec0.remove_subnode("cbas")

    # 7. Wi-Fi 射频校准变体 -> GO_MRBLAND
    wifi = wdt.get_node("/soc@0/wifi@18800000")
    assert wifi is not None, "未找到 wifi@18800000 节点"
    wifi.set_property("qcom,ath10k-calibration-variant", "GO_MRBLAND")

    # 8. 移除 wormdingler 专属的外壳温控热敏电阻节点
    tz = wdt.get_node("/thermal-zones")
    if tz and tz.get_subnode("skin-temp-thermal"):
        tz.remove_subnode("skin-temp-thermal")
    adc_tm = wdt.get_node("/soc@0/spmi@c440000/pmic@0/adc-tm@3500")
    if adc_tm and adc_tm.get_subnode("skin-temp-thermistor@1"):
        adc_tm.remove_subnode("skin-temp-thermistor@1")

    dtb_bytes = wdt.to_dtb(version=17)
    verify_dt = fdt.parse_dtb(dtb_bytes)
    return dtb_bytes, verify_dt


def strip_dm_verity_cmdline(cmdline):
    """移除 dm-verity 参数，将 root 改为 PARTUUID=%U/PARTNROFF=1 以允许对 ROOT 分区打补丁。"""
    # 移除 dm="..."
    s = re.sub(r'\bdm="[^"]*"\s*', "", cmdline)
    # 移除 dm_verity.* 与 cros_lsb_release_hash=*
    s = re.sub(r"\bdm_verity\.[^\s]+\s*", "", s)
    s = re.sub(r"\bcros_lsb_release_hash=[^\s]+\s*", "", s)
    # 替换 root=/dev/dm-0 -> root=PARTUUID=%U/PARTNROFF=1
    s = re.sub(r"\broot=/dev/dm-0\b", "root=PARTUUID=%U/PARTNROFF=1", s)
    # 规整多余空格
    s = re.sub(r"\s+", " ", s).strip()
    return s


def parse_vbpubk_raw(blob):
    arrsize, _ = struct.unpack("<II", blob[:8])
    n_words = struct.unpack(f"<{arrsize}I", blob[8 : 8 + arrsize * 4])
    n = 0
    for i, w in enumerate(n_words):
        n |= w << (32 * i)
    return rsa.RSAPublicNumbers(e=65537, n=n).public_key(), arrsize


def load_vbprivk(path):
    raw = open(path, "rb").read()
    alg = struct.unpack("<Q", raw[:8])[0]
    priv = load_der_private_key(raw[8:], password=None)
    return alg, priv


def load_vbpubk(path):
    raw = open(path, "rb").read()
    key_off, key_sz, alg, kver = struct.unpack("<QQQQ", raw[:32])
    pub, _ = parse_vbpubk_raw(raw[key_off : key_off + key_sz])
    return alg, kver, pub


def verify_kernel_blob(data, label, subkey_pub=None, subkey_alg=7):
    assert data[:8] == b"CHROMEOS", f"无效的 vboot 内核魔数: {data[:8]}"
    kb_maj, kb_min, kb_sz = struct.unpack("<IIQ", data[8:24])
    kb_sig_off, kb_sig_sz, kb_sig_dsz = struct.unpack("<QQQ", data[24:48])
    kb_hash_off, kb_hash_sz, kb_hash_dsz = struct.unpack("<QQQ", data[48:72])
    dk_off, dk_sz, dk_alg, dk_ver = struct.unpack("<QQQQ", data[80:112])

    h_exp = data[48 + kb_hash_off : 48 + kb_hash_off + kb_hash_sz]
    h_act = hashlib.sha512(data[:kb_hash_dsz]).digest()
    assert h_exp == h_act, "Keyblock SHA512 校验失败"

    if subkey_pub is not None:
        sk_hash = hashes.SHA256() if subkey_alg in (1, 4, 7) else hashes.SHA512()
        sig = data[24 + kb_sig_off : 24 + kb_sig_off + kb_sig_sz]
        subkey_pub.verify(sig, data[:kb_sig_dsz], padding.PKCS1v15(), sk_hash)

    data_pub, _ = parse_vbpubk_raw(data[80 + dk_off : 80 + dk_off + dk_sz])

    p = data[kb_sz:]
    psz = struct.unpack("<Q", p[0:8])[0]
    psig_off, psig_sz, psig_dsz = struct.unpack("<QQQ", p[8:32])
    pmaj, pmin, kver = struct.unpack("<IIQ", p[32:48])
    body_load, boot_addr, boot_sz = struct.unpack("<QQQ", p[48:72])
    bsig_off, bsig_sz, bsig_dsz = struct.unpack("<QQQ", p[72:96])
    _, _, pflags = struct.unpack("<QQI", p[96:116])

    hash_alg = hashes.SHA256() if dk_alg in (1, 4, 7) else hashes.SHA512()
    psig = p[8 + psig_off : 8 + psig_off + psig_sz]
    data_pub.verify(psig, p[0:psig_dsz], padding.PKCS1v15(), hash_alg)

    body = data[kb_sz + psz : kb_sz + psz + bsig_dsz]
    bsig = p[72 + bsig_off : 72 + bsig_off + bsig_sz]
    data_pub.verify(bsig, body, padding.PKCS1v15(), hash_alg)

    print(
        f"      [{label}] 验签通过 (keyblock v{kb_maj}.{kb_min}, preamble v{pmaj}.{pmin}, "
        f"body_off=0x{kb_sz+psz:x}, body_sz=0x{bsig_dsz:x}, kver={kver})"
    )
    return {
        "kb_sz": kb_sz,
        "psz": psz,
        "body_load": body_load,
        "boot_addr": boot_addr,
        "boot_sz": boot_sz,
        "bsig_dsz": bsig_dsz,
        "body_off": kb_sz + psz,
        "kver": kver,
        "flags": pflags,
    }


def ensure_devkeys(devkeys_dir):
    os.makedirs(devkeys_dir, exist_ok=True)
    for fn in DEVKEY_FILES:
        dst = os.path.join(devkeys_dir, fn)
        if os.path.exists(dst) and os.path.getsize(dst) > 0:
            continue
        url = DEVKEYS_BASE_URL + fn + "?format=TEXT"
        print(f"      正在下载公开 ChromiumOS devkey: {fn}")
        raw = base64.b64decode(urllib.request.urlopen(url, timeout=20).read())
        with open(dst, "wb") as f:
            f.write(raw)


def main():
    parser = argparse.ArgumentParser(
        description="从官方 strongbad 恢复镜像构建适用于 Lenovo 10e Gen 2 (mrbland) 的 ChromeOS 内核与 DTB"
    )
    src_group = parser.add_mutually_exclusive_group(required=True)
    src_group.add_argument(
        "--recovery", help="官方 strongbad 恢复镜像路径（.zip 或 .bin）"
    )
    src_group.add_argument(
        "--kern", help="已提取的官方 KERN-B / KERN-A 原始内核镜像路径"
    )
    parser.add_argument("--out", default="./build", help="输出目录（默认 ./build）")
    parser.add_argument(
        "--devkeys", default="./devkeys", help="ChromiumOS devkeys 目录（默认 ./devkeys，缺失自动下载）"
    )
    parser.add_argument(
        "--sku", type=int, default=1536, help="mrbland SKU 编号（默认 1536，对应 google,mrbland-sku1536）"
    )
    parser.add_argument(
        "--keep-verity",
        action="store_true",
        help="保留原版 dm-verity 启动参数（默认关闭以便给 ROOT 分区打安全补丁）",
    )
    args = parser.parse_args()

    os.makedirs(args.out, exist_ok=True)

    # 1. 读取官方内核分区并验证原版签名
    if args.recovery:
        orig_kern = extract_kernel_from_recovery(args.recovery)
    else:
        print(f"[1/5] 正在读取官方内核镜像: {args.kern}")
        with open(args.kern, "rb") as f:
            orig_kern = f.read()

    info = verify_kernel_blob(orig_kern, "官方原版内核")

    # 2. 解析 FIT 镜像并提取 wormdingler-sku0 DTB
    print("[2/5] 正在解析 FIT 镜像并生成 mrbland 设备树...")
    fit_off = info["body_off"]
    _, totalsize = struct.unpack(">II", orig_kern[fit_off : fit_off + 8])
    fit_bytes = orig_kern[fit_off : fit_off + totalsize]
    fit_dt = fdt.parse_dtb(fit_bytes)

    images = fit_dt.get_node("images")
    configs = fit_dt.get_node("configurations")

    worm_fdt_name = None
    max_fdt_idx = 0
    max_conf_idx = 0
    for node in images.nodes:
        m = re.match(r"^fdt-(\d+)$", node.name)
        if m:
            max_fdt_idx = max(max_fdt_idx, int(m.group(1)))
    for cfg in configs.nodes:
        m = re.match(r"^conf-(\d+)$", cfg.name)
        if m:
            max_conf_idx = max(max_conf_idx, int(m.group(1)))
        comp = cfg.get_property("compatible")
        if comp and "google,wormdingler-sku0" in [str(v) for v in comp]:
            worm_fdt_name = cfg.get_property("fdt").value

    if not worm_fdt_name:
        raise RuntimeError("未在 FIT 中找到 google,wormdingler-sku0 配置节点")

    worm_node = images.get_subnode(worm_fdt_name)
    worm_raw = get_prop_bytes(worm_node, "data")
    worm_comp = worm_node.get_property("compression").value
    worm_dtb = decompress_lz4(worm_raw) if worm_comp == "lz4" else worm_raw
    print(f"      已提取基线设备树 {worm_fdt_name} ({len(worm_dtb)} bytes)")

    mrbland_dtb, verify_dt = build_mrbland_dtb(worm_dtb, sku=args.sku)
    dtb_path = os.path.join(args.out, "mrbland_r158.dtb")
    dts_path = os.path.join(args.out, "mrbland_r158.dts")
    with open(dtb_path, "wb") as f:
        f.write(mrbland_dtb)
    with open(dts_path, "w", encoding="utf-8", newline="\n") as f:
        f.write(verify_dt.to_dts())
    print(f"      已生成 {dtb_path} ({len(mrbland_dtb)} bytes) 与 {dts_path}")

    # 3. 压缩并注入 FIT
    print("[3/5] 正在压缩 DTB 并注入 FIT 镜像...")
    mrbland_lz4 = lz4.frame.compress(
        mrbland_dtb,
        compression_level=lz4.frame.COMPRESSIONLEVEL_MAX,
        block_size=lz4.frame.BLOCKSIZE_MAX256KB,
        block_linked=False,
        content_checksum=True,
        store_size=False,
    )
    assert lz4.frame.decompress(mrbland_lz4) == mrbland_dtb, "LZ4 压缩回环校验失败"

    new_fdt_name = f"fdt-{max_fdt_idx + 1}"
    new_conf_name = f"conf-{max_conf_idx + 1}"

    new_fdt = fdt.Node(new_fdt_name)
    new_fdt.append(fdt.PropStrings("description", "sc7180-trogdor-mrbland-rev1-auo.dtb"))
    new_fdt.append(fdt.PropBytes("data", data=list(mrbland_lz4)))
    new_fdt.append(fdt.PropStrings("type", "flat_dt"))
    new_fdt.append(fdt.PropStrings("arch", "arm64"))
    new_fdt.append(fdt.PropStrings("compression", "lz4"))
    images.append(new_fdt)

    new_conf = fdt.Node(new_conf_name)
    new_conf.append(fdt.PropStrings("kernel", "kernel-1"))
    new_conf.append(fdt.PropStrings("fdt", new_fdt_name))
    new_conf.append(
        fdt.PropStrings("compatible", f"google,mrbland-sku{args.sku}", "qcom,sc7180")
    )
    configs.append(new_conf)

    new_fit_bytes = fit_dt.to_dtb(version=17)
    print(
        f"      已注入 {new_fdt_name} / {new_conf_name} (google,mrbland-sku{args.sku}), "
        f"FIT 大小={len(new_fit_bytes)} bytes"
    )

    # 4. 处理内核启动参数
    print("[4/5] 正在准备内核启动参数...")
    orig_body = orig_kern[info["body_off"] : info["body_off"] + info["bsig_dsz"]]
    cpos = orig_body.find(b"console=")
    cend = orig_body.find(b"\x00", cpos)
    orig_cmdline = orig_body[cpos:cend].decode("ascii")
    boot_rel_off = info["boot_addr"] - info["body_load"]
    cmd_block_len = boot_rel_off - cpos

    if args.keep_verity:
        cmdline = orig_cmdline
        out_name = "mrbland_r158_kern_verity.img"
    else:
        cmdline = strip_dm_verity_cmdline(orig_cmdline)
        out_name = "mrbland_r158_kern_noverity.img"

    print(f"      cmdline: {cmdline}")
    cmdline_bytes = cmdline.encode("ascii")
    assert len(cmdline_bytes) + 1 <= cmd_block_len, "cmdline 超过允许长度"

    # 5. 使用 ChromiumOS 官方公开 devkeys 进行 vboot2 签名与验签
    print("[5/5] 正在使用 devkeys 进行 vboot2 签名并校验...")
    ensure_devkeys(args.devkeys)

    kb_bytes = open(os.path.join(args.devkeys, "kernel.keyblock"), "rb").read()
    dk_alg, dk_priv = load_vbprivk(
        os.path.join(args.devkeys, "kernel_data_key.vbprivk")
    )
    sk_alg, _, subkey_pub = load_vbpubk(
        os.path.join(args.devkeys, "kernel_subkey.vbpubk")
    )
    assert dk_alg == 4, f"预期 RSA2048-SHA256 (alg=4)，实际为 {dk_alg}"

    fit_padded_len = (len(new_fit_bytes) + 0xFFF) & ~0xFFF
    fit_padded = new_fit_bytes + b"\x00" * (fit_padded_len - len(new_fit_bytes))
    cmd_block = cmdline_bytes + b"\x00" * (cmd_block_len - len(cmdline_bytes))
    boot_block = b"\x00" * info["boot_sz"]

    new_body = fit_padded + cmd_block + boot_block
    body_load = info["body_load"]
    new_boot_addr = body_load + fit_padded_len + cmd_block_len

    body_sig = dk_priv.sign(new_body, padding.PKCS1v15(), hashes.SHA256())
    psz = 0x10000 - len(kb_bytes)
    bsig_abs = 116
    psig_abs = bsig_abs + 256
    preamble_prefix = struct.pack("<Q QQQ", psz, psig_abs - 8, 256, psig_abs)
    signed_part_hdr = struct.pack(
        "<IIQ QQQ QQQ QQI",
        2,
        2,
        info["kver"],
        body_load,
        new_boot_addr,
        info["boot_sz"],
        bsig_abs - 72,
        256,
        len(new_body),
        0,
        0,
        info["flags"],
    )
    signed_data = preamble_prefix + signed_part_hdr + body_sig
    preamble_sig = dk_priv.sign(signed_data, padding.PKCS1v15(), hashes.SHA256())
    preamble = signed_data + preamble_sig
    preamble_padded = preamble + b"\x00" * (psz - len(preamble))

    full_kern = kb_bytes + preamble_padded + new_body
    verify_kernel_blob(full_kern, "mrbland 自定义内核", subkey_pub=subkey_pub, subkey_alg=sk_alg)

    kern_out_path = os.path.join(args.out, out_name)
    with open(kern_out_path, "wb") as f:
        f.write(full_kern)

    sha256 = hashlib.sha256(full_kern).hexdigest()
    print(f"\n构建完成！")
    print(f"  内核镜像: {kern_out_path} ({len(full_kern) / 1024 / 1024:.2f} MB)")
    print(f"  SHA256:   {sha256}")
    print(f"  DTB 文件: {dtb_path}")


if __name__ == "__main__":
    main()
