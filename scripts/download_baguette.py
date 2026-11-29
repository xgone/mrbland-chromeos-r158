#!/usr/bin/env python3
"""
ChromeOS 158 Linux 开发环境（Baguette ARM64）官方镜像多线程断点续传下载脚本

说明：
在弱网环境下，ChromeOS 设置向导的单线程下载容易超时失败。
本脚本支持 16 线程 HTTP Range 分片断点续传并强制校验 SHA256。
下载完成后将文件传入平板并执行：
  vmc create --vm-type BAGUETTE --source <文件名> --size 10G termina
之后再点击「设置 -> 开发者 -> Linux 开发环境 -> 安装」即可直接跳过下载。

获取当前系统所需 URL 与 SHA256（在平板 root 终端执行）：
  dbus-send --system --print-reply --dest=org.chromium.VmConcierge \
    /org/chromium/VmConcierge org.chromium.VmConcierge.GetBaguetteImageUrl
"""

import argparse
import hashlib
import os
import sys
import time
import urllib.request
from concurrent.futures import ThreadPoolExecutor, as_completed

DEFAULT_URL = (
    "https://storage.googleapis.com/cros-containers/baguette/images/"
    "baguette_rootfs_arm64_2026-10-25-000117_1460ad55824a2e2bf6e3c197646dcce178fd94dd.img.zstd"
)
DEFAULT_SHA256 = "2a39969c8976e9eb507a8be6becd3b5a6c823598f38f38e55e364218735ae05b"


def main():
    parser = argparse.ArgumentParser(description="多线程下载并校验 ChromeOS Baguette ARM64 镜像")
    parser.add_argument("--url", default=DEFAULT_URL, help="官方 Baguette .img.zstd 镜像 URL")
    parser.add_argument("--sha256", default=DEFAULT_SHA256, help="预期 SHA256 校验值")
    parser.add_argument(
        "--out",
        default="./baguette_rootfs_arm64.img.zstd",
        help="输出文件路径（默认 ./baguette_rootfs_arm64.img.zstd）",
    )
    parser.add_argument("--workers", type=int, default=16, help="并发线程数（默认 16）")
    parser.add_argument("--chunk-mb", type=int, default=4, help="单片大小 MB（默认 4）")
    args = parser.parse_args()

    req = urllib.request.Request(args.url, method="HEAD", headers={"User-Agent": "Mozilla/5.0"})
    with urllib.request.urlopen(req, timeout=20) as resp:
        total_size = int(resp.headers["Content-Length"])

    chunk_dir = args.out + ".chunks"
    os.makedirs(chunk_dir, exist_ok=True)
    chunk_size = args.chunk_mb * 1024 * 1024

    chunks = []
    pos, idx = 0, 0
    while pos < total_size:
        end = min(pos + chunk_size - 1, total_size - 1)
        chunks.append((idx, pos, end))
        pos = end + 1
        idx += 1

    print(f"镜像大小: {total_size / 1024 / 1024:.2f} MB, 共 {len(chunks)} 片, 线程数={args.workers}")

    def download_chunk(i, start, end):
        expected_len = end - start + 1
        part_path = os.path.join(chunk_dir, f"chunk_{i:04d}.part")
        if os.path.exists(part_path) and os.path.getsize(part_path) == expected_len:
            return expected_len
        for attempt in range(1, 10):
            try:
                r = urllib.request.Request(
                    args.url,
                    headers={"Range": f"bytes={start}-{end}", "User-Agent": "Mozilla/5.0"},
                )
                with urllib.request.urlopen(r, timeout=30) as resp:
                    buf = bytearray()
                    while True:
                        data = resp.read(256 * 1024)
                        if not data:
                            break
                        buf.extend(data)
                    if len(buf) != expected_len:
                        raise IOError(f"分片长度不匹配: {len(buf)} != {expected_len}")
                    tmp = part_path + ".tmp"
                    with open(tmp, "wb") as f:
                        f.write(buf)
                    os.replace(tmp, part_path)
                    return expected_len
            except Exception:
                if attempt == 9:
                    raise
                time.sleep(min(attempt * 2, 10))

    t0 = time.time()
    done_bytes = 0
    done_chunks = 0
    with ThreadPoolExecutor(max_workers=args.workers) as ex:
        futs = [ex.submit(download_chunk, i, s, e) for (i, s, e) in chunks]
        for fut in as_completed(futs):
            done_bytes += fut.result()
            done_chunks += 1
            if done_chunks % 5 == 0 or done_chunks == len(chunks):
                elapsed = max(time.time() - t0, 0.01)
                mb = done_bytes / 1024 / 1024
                pct = done_bytes * 100.0 / total_size
                print(f"[{done_chunks}/{len(chunks)}] {pct:5.1f}% ({mb:.1f} MB) avg={mb / elapsed:.2f} MB/s")

    print("正在合并分片并校验 SHA256...")
    h = hashlib.sha256()
    with open(args.out, "wb") as out:
        for i, _, _ in chunks:
            p = os.path.join(chunk_dir, f"chunk_{i:04d}.part")
            with open(p, "rb") as f:
                data = f.read()
            out.write(data)
            h.update(data)

    digest = h.hexdigest()
    print("SHA256:", digest)
    if args.sha256 and digest.lower() != args.sha256.lower():
        print(f"错误: SHA256 校验失败，预期 {args.sha256}", file=sys.stderr)
        sys.exit(2)

    print("校验通过！输出文件:", args.out)


if __name__ == "__main__":
    main()
