#!/usr/bin/env python3
"""输出镜像的架构列表与大小（压缩后），供同步结果回复使用。

用法：manifest_info.py <镜像引用> <源 manifest 文件> <all|system>
第 1 行：架构，如 linux/amd64, linux/arm64
第 2 行：大小（多架构镜像按 linux/amd64 计算；只同步一个架构时同理）
"""
import json
import subprocess
import sys

INDEX_TYPES = {
    "application/vnd.oci.image.index.v1+json",
    "application/vnd.docker.distribution.manifest.list.v2+json",
}


def human(n):
    if n >= 1 << 30:
        return f"{n / (1 << 30):.1f} GB"
    if n >= 1 << 20:
        return f"{n / (1 << 20):.0f} MB"
    return f"{n / 1024:.0f} KB"


def repo_of(ref):
    if "@sha256:" in ref:
        return ref.split("@", 1)[0]
    return ref.rsplit(":", 1)[0]


def manifest_size(m):
    return sum(int(l.get("size", 0)) for l in m.get("layers", [])) + int(m.get("config", {}).get("size", 0))


def main():
    ref, path, mode = sys.argv[1], sys.argv[2], sys.argv[3]
    with open(path, encoding="utf-8") as f:
        m = json.load(f)
    media = m.get("mediaType", "")
    if media in INDEX_TYPES or "manifests" in m:
        plats, pick = [], None
        for d in m.get("manifests", []):
            p = d.get("platform") or {}
            os_, arch = p.get("os", ""), p.get("architecture", "")
            if not os_ or os_ == "unknown":  # 构建证明（attestation）等非镜像条目
                continue
            name = f"{os_}/{arch}" + (f"/{p['variant']}" if p.get("variant") else "")
            plats.append(name)
            if pick is None or name == "linux/amd64":
                pick = d
        archs = ", ".join(plats) if mode == "all" else "linux/amd64"
        size = "未知"
        if pick:
            try:
                raw = subprocess.run(
                    ["skopeo", "inspect", "--retry-times", "2", "--raw", f"docker://{repo_of(ref)}@{pick['digest']}"],
                    check=True, capture_output=True, text=True, timeout=120,
                ).stdout
                size = human(manifest_size(json.loads(raw)))
            except Exception:  # 大小只用于展示，取不到不影响同步
                pass
        print(archs or "未知")
        print(size)
        return
    arch = "未知"
    try:
        cfg = json.loads(subprocess.run(
            ["skopeo", "inspect", "--retry-times", "2", "--config", f"docker://{ref}"],
            check=True, capture_output=True, text=True, timeout=120,
        ).stdout)
        arch = f"{cfg.get('os', 'linux')}/{cfg.get('architecture', '?')}"
    except Exception:
        pass
    print(arch)
    print(human(manifest_size(m)))


if __name__ == "__main__":
    main()
