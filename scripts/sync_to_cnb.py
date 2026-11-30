#!/usr/bin/env python3
"""
将构建完成的 mrbland ChromeOS Release 产物同步发布到腾讯 CNB (cnb.cool) 公开镜像仓库，
并在仓库 main 分支原子更新 stable/ota-manifest.json（或 beta/ota-manifest.json）。

针对跨海网络特点优化：
- 将 ~1.5 GB 的 ota_rootfs.img.zst 自动切分为 128 MiB 分片，使用 6 线程并发预签名直传腾讯云 COS，
  每片带独立 SHA256 与低速断流自动重试（--speed-time 30 --speed-limit 65536），大幅提升跨海稳定性与速度；
- 客户端 mrbland-update 自动识别分片清单，支持按片断点续传、逐片校验后流式解压写入。

所需环境变量：
  CNB_REPO   目标 CNB 仓库路径（例如 mrbland-ota/releases）
  CNB_TOKEN  CNB 个人访问令牌（需具备 repo-contents:rw 与 repo-release:rw 权限）
"""

import argparse
from concurrent.futures import ThreadPoolExecutor, as_completed
import hashlib
import json
import os
import shutil
import subprocess
import sys
import tempfile
import time
import urllib.error
import urllib.parse
import urllib.request

CNB_API = "https://api.cnb.cool"
CNB_WEB = "https://cnb.cool"
PART_SIZE_BYTES = 128 * 1024 * 1024  # 128 MiB per chunk
UPLOAD_WORKERS = 6


def log(msg):
    print(msg, flush=True)


def cnb_api(method, path_or_url, token, body=None, timeout=30):
    url = path_or_url if path_or_url.startswith("http") else f"{CNB_API}{path_or_url}"
    headers = {
        "Authorization": f"Bearer {token}",
        "Accept": "application/json",
        "User-Agent": "mrbland-cnb-sync",
    }
    data = None
    if body is not None:
        headers["Content-Type"] = "application/json"
        data = json.dumps(body).encode("utf-8")
    req = urllib.request.Request(url, data=data, headers=headers, method=method)
    try:
        with urllib.request.urlopen(req, timeout=timeout) as resp:
            raw = resp.read().decode("utf-8", errors="replace")
            return resp.status, (json.loads(raw) if raw.strip().startswith(("{", "[")) else raw)
    except urllib.error.HTTPError as e:
        raw = e.read().decode("utf-8", errors="replace")
        return e.code, raw


def run_git(args, cwd, token=None):
    proc = subprocess.run(["git"] + args, cwd=cwd, stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True)
    if proc.returncode != 0:
        err = proc.stderr
        if token:
            err = err.replace(token, "***")
        raise RuntimeError(f"git {' '.join(args)} 失败 (rc={proc.returncode}): {err}")
    return proc.stdout.strip()


def cnb_readme_content(repo):
    return (
        "# mrbland ChromeOS 国内高速镜像仓库\n\n"
        "本仓库由 GitHub Actions 自动同步发布，为 Lenovo 10e Chromebook Gen 2 (`mrbland`) "
        "提供中国大陆免代理高速 OTA 更新源与独立工具下载。\n\n"
        "## 一键安装并在线 OTA 升级（免电脑、免 U 盘，原厂 R105 可直升）\n\n"
        "在开发者模式原厂 R105 桌面按 `Ctrl + Alt + T` 打开 Crosh，输入 `shell` 回车后执行：\n\n"
        "```bash\n"
        f"curl -fsSL https://cnb.cool/{repo}/-/git/raw/main/install.sh | sudo bash\n"
        "```\n\n"
        "> 若为 ChromeOS R117+，请按 `Ctrl + Alt + 刷新键 (F2)` 进入 VT2 登录 `root` 后去掉 `sudo` 执行。\n\n"
        "- 项目源码与完整文档：https://github.com/xgone/mrbland-chromeos-r158\n"
        "- 稳定版 OTA 清单：`stable/ota-manifest.json`\n"
        "- 测试版 OTA 清单：`beta/ota-manifest.json`\n"
    )


def ensure_main_branch(repo, token, work_dir):
    clone_dir = os.path.join(work_dir, "cnb_repo")
    if os.path.exists(clone_dir):
        shutil.rmtree(clone_dir)
    auth_url = f"https://cnb:{urllib.parse.quote(token, safe='')}@cnb.cool/{repo}.git"

    ls_out = run_git(["ls-remote", "--heads", auth_url], cwd=work_dir, token=token)
    if "refs/heads/main" in ls_out:
        run_git(["clone", "--depth=1", "-b", "main", auth_url, clone_dir], cwd=work_dir, token=token)
    else:
        os.makedirs(clone_dir, exist_ok=True)
        run_git(["init", "-b", "main"], cwd=clone_dir, token=token)
        run_git(["remote", "add", "origin", auth_url], cwd=clone_dir, token=token)
        readme = os.path.join(clone_dir, "README.md")
        with open(readme, "w", encoding="utf-8", newline="\n") as f:
            f.write(cnb_readme_content(repo))
        run_git(["config", "user.name", "mrbland-bot"], cwd=clone_dir, token=token)
        run_git(["config", "user.email", "mrbland-bot@users.noreply.github.com"], cwd=clone_dir, token=token)
        run_git(["add", "README.md"], cwd=clone_dir, token=token)
        run_git(["commit", "-m", "chore: initialize mrbland CNB OTA mirror repository"], cwd=clone_dir, token=token)
        run_git(["push", "-u", "origin", "main"], cwd=clone_dir, token=token)
        log("已初始化 CNB 空仓库 main 分支。")

    run_git(["config", "user.name", "mrbland-bot"], cwd=clone_dir, token=token)
    run_git(["config", "user.email", "mrbland-bot@users.noreply.github.com"], cwd=clone_dir, token=token)
    return clone_dir


def asset_exists_with_size(repo, tag, filename, expected_size):
    url = f"{CNB_WEB}/{repo}/-/releases/download/{urllib.parse.quote(tag, safe='')}/{urllib.parse.quote(filename, safe='')}"
    req = urllib.request.Request(url, method="HEAD", headers={"User-Agent": "mrbland-cnb-sync"})
    try:
        with urllib.request.urlopen(req, timeout=15) as resp:
            if resp.status == 200:
                cl = resp.headers.get("Content-Length")
                if cl and int(cl) == expected_size:
                    return True
    except Exception:
        return False
    return False


def get_or_create_release(repo, token, tag, title, notes, is_beta):
    code, resp = cnb_api("GET", f"/{repo}/-/releases/tags/{urllib.parse.quote(tag, safe='')}", token)
    if code == 200 and isinstance(resp, dict) and resp.get("id"):
        log(f"复用已有 CNB Release: {tag} (id={resp['id']})")
        return str(resp["id"])

    payload = {
        "tag_name": tag,
        "target_commitish": "main",
        "name": title,
        "body": notes,
        "draft": False,
        "prerelease": is_beta,
        "make_latest": "false" if is_beta else "true",
    }
    code, resp = cnb_api("POST", f"/{repo}/-/releases", token, body=payload)
    if code not in (200, 201) or not isinstance(resp, dict) or not resp.get("id"):
        raise RuntimeError(f"创建 CNB Release 失败 (HTTP {code}): {resp}")
    log(f"已创建 CNB Release: {tag} (id={resp['id']})")
    return str(resp["id"])


def upload_single_asset(repo, token, release_id, file_path, max_attempts=4, max_time_sec=420):
    name = os.path.basename(file_path)
    size = os.path.getsize(file_path)
    mb = size / 1024 / 1024

    for attempt in range(1, max_attempts + 1):
        t0 = time.time()
        try:
            code, resp = cnb_api(
                "POST",
                f"/{repo}/-/releases/{release_id}/asset-upload-url",
                token,
                body={"asset_name": name, "size": size, "overwrite": True},
            )
            if code not in (200, 201) or not isinstance(resp, dict) or not resp.get("upload_url"):
                raise RuntimeError(f"获取预签名地址失败 (HTTP {code}): {resp}")

            upload_url = resp["upload_url"]
            verify_url = resp["verify_url"]

            put_cmd = [
                "curl", "-fsSL",
                "--connect-timeout", "20",
                "--speed-time", "30",
                "--speed-limit", "32768",
                "--max-time", str(max_time_sec),
                "-X", "PUT",
                "-H", "Content-Type: application/octet-stream",
                "-T", file_path,
                upload_url,
            ]
            proc = subprocess.run(put_cmd, stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True)
            if proc.returncode != 0:
                raise RuntimeError(f"PUT rc={proc.returncode}: {proc.stderr.strip()[:240]}")

            v_code, v_resp = cnb_api("POST", verify_url, token, timeout=60)
            if v_code not in (200, 201, 204):
                raise RuntimeError(f"确认落库失败 (HTTP {v_code}): {v_resp}")

            dt = max(time.time() - t0, 0.01)
            log(f"  [完成] {name} ({mb:.2f} MB, {dt:.1f}s, {mb/dt:.2f} MB/s)")
            return name
        except Exception as e:
            log(f"  [重试 {attempt}/{max_attempts}] {name}: {e}")
            if attempt == max_attempts:
                raise
            time.sleep(min(attempt * 5, 15))


def split_file_with_sha256(src_path, out_dir, part_size):
    """将大文件切分为固定大小分片，返回 [{path, filename, size, sha256}]。"""
    base = os.path.basename(src_path)
    parts = []
    idx = 0
    with open(src_path, "rb") as f:
        while True:
            part_name = f"{base}.part{idx:02d}"
            part_path = os.path.join(out_dir, part_name)
            h = hashlib.sha256()
            written = 0
            with open(part_path, "wb") as out:
                while written < part_size:
                    buf = f.read(min(4 * 1024 * 1024, part_size - written))
                    if not buf:
                        break
                    out.write(buf)
                    h.update(buf)
                    written += len(buf)
            if written == 0:
                os.remove(part_path)
                break
            parts.append({
                "path": part_path,
                "filename": part_name,
                "size": written,
                "sha256": h.hexdigest(),
            })
            idx += 1
    return parts


def main():
    parser = argparse.ArgumentParser(description="将 mrbland Release 产物高速并发分片同步至腾讯 CNB")
    parser.add_argument("--release-dir", required=True, help="包含全部 Release 附件与 ota-manifest.json 的目录")
    parser.add_argument("--tag", required=True, help="Release 标签名（如 R158-16868.24.0）")
    parser.add_argument("--title", required=True, help="Release 标题")
    parser.add_argument("--notes-file", required=True, help="Release 说明 Markdown 文件")
    parser.add_argument("--channel", default="STABLE", choices=["STABLE", "BETA"])
    parser.add_argument("--repo-root", default=os.path.abspath(os.path.join(os.path.dirname(__file__), "..")), help="本地源码仓库根目录（用于同步 install.sh 与 scripts/mrbland-update）")
    parser.add_argument("--force-upload", action="store_true", help="强制重新上传所有大文件分片（默认跳过 CNB 上已存在且大小一致的分片）")
    parser.add_argument("--include-usb", action="store_true", help="同时分片上传 usb.img.xz（默认优先保障 OTA 镜像快速上线）")
    args = parser.parse_args()

    repo = os.environ.get("CNB_REPO", "").strip().strip("/")
    token = os.environ.get("CNB_TOKEN", "").strip()
    if not repo or not token:
        log("未配置 CNB_REPO 或 CNB_TOKEN，跳过 CNB 同步。")
        return

    notes = open(args.notes_file, "r", encoding="utf-8").read()
    is_beta = args.channel.upper() != "STABLE"
    channel_dir = "beta" if is_beta else "stable"

    orig_mf = json.load(open(os.path.join(args.release_dir, "ota-manifest.json"), "r", encoding="utf-8"))
    kern_file = orig_mf["kernel"]["filename"]
    root_file = orig_mf["rootfs"]["filename"]
    root_path = os.path.join(args.release_dir, root_file)

    work_dir = tempfile.mkdtemp(prefix="mrbland_cnb_")
    parts_dir = os.path.join(work_dir, "parts")
    os.makedirs(parts_dir, exist_ok=True)

    try:
        clone_dir = ensure_main_branch(repo, token, work_dir)
        release_id = get_or_create_release(repo, token, args.tag, args.title, notes, is_beta)

        # 1. 切分 1.5 GB OTA RootFS 为 128 MiB 分片
        log(f"正在将 {root_file} 切分为 128 MiB 分片以便跨海并发上传...")
        root_parts = split_file_with_sha256(root_path, parts_dir, PART_SIZE_BYTES)
        log(f"切分完成：共 {len(root_parts)} 片。")

        # 收集待上传的小文件（始终刷新上传，确保独立工具二进制与元数据实时生效）
        small_files = []
        has_ui_bin = False
        for fn in sorted(os.listdir(args.release_dir)):
            fp = os.path.join(args.release_dir, fn)
            if not os.path.isfile(fp):
                continue
            if fn == root_file or fn == "ota-manifest.json":
                continue
            if fn.endswith("_usb.img.xz"):
                continue
            if fn == "mrbland-updater-ui-linux-arm64":
                has_ui_bin = True
            small_files.append(fp)

        # 过滤掉 CNB 上已存在且大小一致的 128 MiB 分片（除非 --force-upload）
        pending_parts = []
        skipped_parts = 0
        for p in root_parts:
            if not args.force_upload and asset_exists_with_size(repo, args.tag, p["filename"], p["size"]):
                skipped_parts += 1
            else:
                pending_parts.append(p["path"])
        if skipped_parts:
            log(f"跳过 {skipped_parts}/{len(root_parts)} 个 CNB 上已存在且大小一致的 RootFS 分片。")

        upload_queue = small_files + pending_parts
        log(f"开始并发上传 {len(upload_queue)} 个附件（小文件={len(small_files)}，分片={len(pending_parts)}，并发={UPLOAD_WORKERS}）...")
        t_all = time.time()
        with ThreadPoolExecutor(max_workers=UPLOAD_WORKERS) as ex:
            futs = [ex.submit(upload_single_asset, repo, token, release_id, fp) for fp in upload_queue]
            for fut in as_completed(futs):
                fut.result()
        log(f"全部附件上传完成，耗时 {time.time() - t_all:.1f}s！")

        # 2. 生成带 CNB 直链与分片列表的 channel/ota-manifest.json 并原子推送到 main 分支
        dl_base = f"{CNB_WEB}/{repo}/-/releases/download/{args.tag}"
        cnb_mf = json.loads(json.dumps(orig_mf))
        cnb_mf["source"] = "cnb"
        cnb_mf["release_url"] = f"{CNB_WEB}/{repo}/-/releases/tag/{args.tag}"
        cnb_mf["kernel"]["url"] = f"{dl_base}/{kern_file}"
        cnb_mf["rootfs"]["url"] = f"{dl_base}/{root_file}"
        cnb_mf["rootfs"]["parts"] = [
            {
                "filename": p["filename"],
                "size": p["size"],
                "sha256": p["sha256"],
                "url": f"{dl_base}/{p['filename']}",
            }
            for p in root_parts
        ]

        # 同时把更新后的 ota-manifest.json 也覆写上传到 CNB Release 附件，支持 --tag 指定版本查询
        cnb_mf_asset = os.path.join(work_dir, "ota-manifest.json")
        with open(cnb_mf_asset, "w", encoding="utf-8", newline="\n") as f:
            json.dump(cnb_mf, f, indent=2, ensure_ascii=False)
            f.write("\n")
        upload_single_asset(repo, token, release_id, cnb_mf_asset)

        out_dir = os.path.join(clone_dir, channel_dir)
        os.makedirs(out_dir, exist_ok=True)
        shutil.copyfile(cnb_mf_asset, os.path.join(out_dir, "ota-manifest.json"))

        # 同步一键安装脚本 install.sh、独立更新器 scripts/mrbland-update 与说明页 README.md 到 CNB main 分支
        git_paths = [f"{channel_dir}/ota-manifest.json", "README.md"]
        with open(os.path.join(clone_dir, "README.md"), "w", encoding="utf-8", newline="\n") as f:
            f.write(cnb_readme_content(repo))

        src_install = os.path.join(args.repo_root, "install.sh")
        if os.path.isfile(src_install):
            dst_install = os.path.join(clone_dir, "install.sh")
            shutil.copyfile(src_install, dst_install)
            os.chmod(dst_install, 0o755)
            git_paths.append("install.sh")

        src_updater = os.path.join(args.repo_root, "scripts", "mrbland-update")
        if os.path.isfile(src_updater):
            dst_updater_dir = os.path.join(clone_dir, "scripts")
            os.makedirs(dst_updater_dir, exist_ok=True)
            dst_updater = os.path.join(dst_updater_dir, "mrbland-update")
            shutil.copyfile(src_updater, dst_updater)
            os.chmod(dst_updater, 0o755)
            git_paths.append("scripts/mrbland-update")

        run_git(["add"] + git_paths, cwd=clone_dir, token=token)
        if run_git(["status", "--porcelain"], cwd=clone_dir, token=token):
            run_git(["commit", "-m", f"ota({channel_dir}): publish {args.tag} ({len(root_parts)} parts) & sync standalone tools"], cwd=clone_dir, token=token)
            run_git(["push", "origin", "main"], cwd=clone_dir, token=token)
            log(f"已更新 CNB 静态清单与一键脚本: {CNB_WEB}/{repo}/-/git/raw/main/install.sh")

        # 3. 端到端匿名可访问性校验（清单 + 首片附件 + 一键安装脚本 + 独立 UI 工具）
        raw_mf_url = f"{CNB_WEB}/{repo}/-/git/raw/main/{channel_dir}/ota-manifest.json"
        req = urllib.request.Request(raw_mf_url, headers={"User-Agent": "mrbland-cnb-verify"})
        with urllib.request.urlopen(req, timeout=20) as r:
            verified = json.loads(r.read().decode("utf-8"))
            assert verified["tag"] == args.tag, f"Tag mismatch: {verified['tag']} != {args.tag}"
            assert len(verified["rootfs"]["parts"]) == len(root_parts)

        raw_checks = [
            f"{CNB_WEB}/{repo}/-/git/raw/main/install.sh",
            f"{CNB_WEB}/{repo}/-/git/raw/main/scripts/mrbland-update",
        ]
        for u in raw_checks:
            req_g = urllib.request.Request(u, headers={"User-Agent": "mrbland-cnb-verify"})
            with urllib.request.urlopen(req_g, timeout=20) as rg:
                assert rg.status == 200 and len(rg.read()) > 100, f"GET {u} failed"

        head_checks = [verified["rootfs"]["parts"][0]["url"]]
        if has_ui_bin:
            head_checks.append(f"{dl_base}/mrbland-updater-ui-linux-arm64")

        for u in head_checks:
            req_h = urllib.request.Request(u, method="HEAD", headers={"User-Agent": "mrbland-cnb-verify"})
            with urllib.request.urlopen(req_h, timeout=20) as rh:
                assert rh.status == 200, f"HEAD {u} returned {rh.status}"
        log(f"CNB 匿名公开校验全部通过！共校验 {len(raw_checks) + len(head_checks) + 1} 个匿名直链。")
    finally:
        shutil.rmtree(work_dir, ignore_errors=True)


if __name__ == "__main__":
    main()
