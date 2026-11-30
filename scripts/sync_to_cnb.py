#!/usr/bin/env python3
"""
将构建完成的 mrbland ChromeOS Release 产物同步发布到腾讯 CNB (cnb.cool) 公开镜像仓库，
并在仓库 main 分支原子更新 stable/ota-manifest.json（或 beta/ota-manifest.json），
供国内平板通过免登录直连高速拉取 OTA 清单与镜像。

所需环境变量：
  CNB_REPO   目标 CNB 仓库路径（例如 mrbland-ota/releases）
  CNB_TOKEN  CNB 个人访问令牌（需具备 repo-contents:rw 与 repo-release:rw 权限）
"""

import argparse
import json
import os
import shutil
import subprocess
import sys
import tempfile
import urllib.error
import urllib.parse
import urllib.request

CNB_API = "https://api.cnb.cool"
CNB_WEB = "https://cnb.cool"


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
    cmd = ["git"] + args
    proc = subprocess.run(cmd, cwd=cwd, stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True)
    if proc.returncode != 0:
        err = proc.stderr
        if token:
            err = err.replace(token, "***")
        raise RuntimeError(f"git {' '.join(args)} 失败 (rc={proc.returncode}): {err}")
    return proc.stdout.strip()


def ensure_main_branch(repo, token, work_dir):
    """确保 CNB 仓库存在 main 分支（若为空仓库则自动初始化 README），返回本地克隆路径。"""
    clone_dir = os.path.join(work_dir, "cnb_repo")
    if os.path.exists(clone_dir):
        shutil.rmtree(clone_dir)
    auth_url = f"https://cnb:{urllib.parse.quote(token, safe='')}@cnb.cool/{repo}.git"

    # 检查远端是否已有分支
    ls_out = run_git(["ls-remote", "--heads", auth_url], cwd=work_dir, token=token)
    if "refs/heads/main" in ls_out:
        run_git(["clone", "--depth=1", "-b", "main", auth_url, clone_dir], cwd=work_dir, token=token)
    else:
        os.makedirs(clone_dir, exist_ok=True)
        run_git(["init", "-b", "main"], cwd=clone_dir, token=token)
        run_git(["remote", "add", "origin", auth_url], cwd=clone_dir, token=token)
        readme = os.path.join(clone_dir, "README.md")
        with open(readme, "w", encoding="utf-8", newline="\n") as f:
            f.write(
                "# mrbland ChromeOS 国内高速镜像仓库\n\n"
                "本仓库由 GitHub Actions 自动同步发布，为 Lenovo 10e Chromebook Gen 2 (`mrbland`) "
                "提供中国大陆高速免代理 OTA 更新源。\n\n"
                "- 项目源码与完整文档：https://github.com/xgone/mrbland-chromeos-r158\n"
                "- 稳定版 OTA 清单：`stable/ota-manifest.json`\n"
                "- 测试版 OTA 清单：`beta/ota-manifest.json`\n"
            )
        run_git(["config", "user.name", "mrbland-bot"], cwd=clone_dir, token=token)
        run_git(["config", "user.email", "mrbland-bot@users.noreply.github.com"], cwd=clone_dir, token=token)
        run_git(["add", "README.md"], cwd=clone_dir, token=token)
        run_git(["commit", "-m", "chore: initialize mrbland CNB OTA mirror repository"], cwd=clone_dir, token=token)
        run_git(["push", "-u", "origin", "main"], cwd=clone_dir, token=token)
        print("已初始化 CNB 空仓库 main 分支。")

    run_git(["config", "user.name", "mrbland-bot"], cwd=clone_dir, token=token)
    run_git(["config", "user.email", "mrbland-bot@users.noreply.github.com"], cwd=clone_dir, token=token)
    return clone_dir


def get_or_create_release(repo, token, tag, title, notes, is_beta):
    code, resp = cnb_api("GET", f"/{repo}/-/releases/tags/{urllib.parse.quote(tag, safe='')}", token)
    if code == 200 and isinstance(resp, dict) and resp.get("id"):
        print(f"复用已有 CNB Release: {tag} (id={resp['id']})")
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
    print(f"已创建 CNB Release: {tag} (id={resp['id']})")
    return str(resp["id"])


def upload_asset(repo, token, release_id, file_path):
    name = os.path.basename(file_path)
    size = os.path.getsize(file_path)
    print(f"  [上传] {name} ({size / 1024 / 1024:.2f} MB)...")

    code, resp = cnb_api(
        "POST",
        f"/{repo}/-/releases/{release_id}/asset-upload-url",
        token,
        body={"asset_name": name, "size": size, "overwrite": True},
    )
    if code not in (200, 201) or not isinstance(resp, dict) or not resp.get("upload_url"):
        raise RuntimeError(f"获取 {name} 预签名上传地址失败 (HTTP {code}): {resp}")

    upload_url = resp["upload_url"]
    verify_url = resp["verify_url"]

    # 使用 curl -T 流式直传到腾讯云 COS 预签名地址（不带 CNB Authorization，低内存占用）
    put_cmd = [
        "curl", "-fsSL", "--retry", "5", "--retry-delay", "5",
        "-X", "PUT",
        "-H", "Content-Type: application/octet-stream",
        "-T", file_path,
        upload_url,
    ]
    proc = subprocess.run(put_cmd, stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True)
    if proc.returncode != 0:
        raise RuntimeError(f"PUT 上传 {name} 失败: {proc.stderr[:400]}")

    # 确认落库（必须带 CNB Token）
    v_code, v_resp = cnb_api("POST", verify_url, token, timeout=60)
    if v_code not in (200, 201, 204):
        raise RuntimeError(f"确认落库 {name} 失败 (HTTP {v_code}): {v_resp}")
    print(f"  [完成] {name} 已落库")


def main():
    parser = argparse.ArgumentParser(description="将 mrbland Release 产物同步至腾讯 CNB")
    parser.add_argument("--release-dir", required=True, help="包含全部 Release 附件与 ota-manifest.json 的目录")
    parser.add_argument("--tag", required=True, help="Release 标签名（如 R158-16868.24.0）")
    parser.add_argument("--title", required=True, help="Release 标题")
    parser.add_argument("--notes-file", required=True, help="Release 说明 Markdown 文件")
    parser.add_argument("--channel", default="STABLE", choices=["STABLE", "BETA"])
    args = parser.parse_args()

    repo = os.environ.get("CNB_REPO", "").strip().strip("/")
    token = os.environ.get("CNB_TOKEN", "").strip()
    if not repo or not token:
        print("未配置 CNB_REPO 或 CNB_TOKEN，跳过 CNB 同步。")
        return

    notes = open(args.notes_file, "r", encoding="utf-8").read()
    is_beta = args.channel.upper() != "STABLE"
    channel_dir = "beta" if is_beta else "stable"

    work_dir = tempfile.mkdtemp(prefix="mrbland_cnb_")
    try:
        clone_dir = ensure_main_branch(repo, token, work_dir)
        release_id = get_or_create_release(repo, token, args.tag, args.title, notes, is_beta)

        # 上传全部构建产物（包括 ota-manifest.json、内核、ota_rootfs.img.zst、usb.img.xz、dtb/dts、SHA256SUMS.txt）
        files = sorted(
            os.path.join(args.release_dir, f)
            for f in os.listdir(args.release_dir)
            if os.path.isfile(os.path.join(args.release_dir, f))
        )
        for fp in files:
            upload_asset(repo, token, release_id, fp)

        # 生成带 CNB 直链的 channel/ota-manifest.json 并原子推送到 main 分支
        orig_mf = json.load(open(os.path.join(args.release_dir, "ota-manifest.json"), "r", encoding="utf-8"))
        dl_base = f"{CNB_WEB}/{repo}/-/releases/download/{args.tag}"
        orig_mf["source"] = "cnb"
        orig_mf["release_url"] = f"{CNB_WEB}/{repo}/-/releases/tag/{args.tag}"
        orig_mf["kernel"]["url"] = f"{dl_base}/{orig_mf['kernel']['filename']}"
        orig_mf["rootfs"]["url"] = f"{dl_base}/{orig_mf['rootfs']['filename']}"

        out_dir = os.path.join(clone_dir, channel_dir)
        os.makedirs(out_dir, exist_ok=True)
        out_mf = os.path.join(out_dir, "ota-manifest.json")
        with open(out_mf, "w", encoding="utf-8", newline="\n") as f:
            json.dump(orig_mf, f, indent=2, ensure_ascii=False)
            f.write("\n")

        run_git(["add", f"{channel_dir}/ota-manifest.json"], cwd=clone_dir, token=token)
        status = run_git(["status", "--porcelain"], cwd=clone_dir, token=token)
        if status:
            run_git(["commit", "-m", f"ota({channel_dir}): publish {args.tag}"], cwd=clone_dir, token=token)
            run_git(["push", "origin", "main"], cwd=clone_dir, token=token)
            print(f"已更新 CNB 静态清单: {CNB_WEB}/{repo}/-/git/raw/main/{channel_dir}/ota-manifest.json")
        else:
            print("CNB 静态清单内容无变化。")

        # 端到端匿名可访问性校验
        raw_mf_url = f"{CNB_WEB}/{repo}/-/git/raw/main/{channel_dir}/ota-manifest.json"
        req = urllib.request.Request(raw_mf_url, headers={"User-Agent": "mrbland-cnb-verify"})
        with urllib.request.urlopen(req, timeout=20) as r:
            verified = json.loads(r.read().decode("utf-8"))
            assert verified["tag"] == args.tag, f"Tag mismatch: {verified['tag']} != {args.tag}"
            print(f"CNB 匿名公开清单校验通过: {raw_mf_url} -> {verified['tag']}")
    finally:
        shutil.rmtree(work_dir, ignore_errors=True)


if __name__ == "__main__":
    main()
