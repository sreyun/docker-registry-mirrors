#!/usr/bin/env python3
"""从华为云 SWR 读取命名空间下的全部镜像，生成 IMAGES.md（人看）与 images.json（工具用）。

用法：build-index.py <仓库地址> <命名空间>
需要已配置好 hcloud（AK/SK 与区域）。
"""
import json
import re
import subprocess
import urllib.request
import sys
from collections import defaultdict
from datetime import datetime, timezone

PAGE = 100
OLLAMA_HOST = "registry.ollama.ai"


def hcloud_list(namespace, offset):
    out = subprocess.run(
        ["hcloud", "SWR", "ListReposDetails", f"--namespace={namespace}",
         f"--limit={PAGE}", f"--offset={offset}"],
        check=True, capture_output=True, text=True, timeout=120,
    ).stdout
    data = json.loads(out)
    if isinstance(data, dict):  # 不同版本 CLI 可能包一层
        for key in ("body", "repos", "data"):
            if isinstance(data.get(key), list):
                return data[key]
        raise SystemExit(f"无法识别的 ListReposDetails 返回：{out[:300]}")
    return data


def revision_size(registry, repo, tags):
    """HuggingFace 模型的实际大小：读取分支标签（如 main）指向的清单，累加各文件大小。

    SWR 返回的仓库大小按标签累加，而 main 与提交 sha 两个标签指向同一份内容，会算成两倍。
    仓库已设为公开，匿名读取即可；失败时返回 None，由调用方退回 SWR 的数值。
    """
    tag = next((t for t in tags if not re.fullmatch(r"[a-f0-9]{40}", t)), tags[0] if tags else None)
    if not tag:
        return None
    try:
        auth = f"https://{registry}/swr/auth/v2/registry/auth/?service={registry}&scope=repository:{repo}:pull"
        with urllib.request.urlopen(auth, timeout=30) as r:
            token = json.load(r)["token"]
        req = urllib.request.Request(
            f"https://{registry}/v2/{repo}/manifests/{tag}",
            headers={"Authorization": f"Bearer {token}", "Accept": "application/vnd.oci.image.manifest.v1+json"},
        )
        with urllib.request.urlopen(req, timeout=30) as r:
            m = json.load(r)
        return sum(int(layer.get("size", 0)) for layer in m.get("layers", []))
    except Exception as e:  # 只影响展示
        print(f"读取 {repo}:{tag} 清单失败：{e}", file=sys.stderr)
        return None


def human(n):
    n = int(n or 0)
    if n >= 1 << 30:
        return f"{n / (1 << 30):.1f} GB"
    if n >= 1 << 20:
        return f"{n / (1 << 20):.0f} MB"
    return f"{max(n, 0) / 1024:.0f} KB"


def main():
    registry, namespace = sys.argv[1], sys.argv[2]
    repos, offset = [], 0
    while True:
        page = hcloud_list(namespace, offset)
        repos.extend(page)
        if len(page) < PAGE:
            break
        offset += PAGE

    items = []
    for r in repos:
        name = str(r.get("name", "")).replace("$", "/")
        # 只收录同步来的内容，且必须已设为公开：
        #   <域名>/...          镜像（registry.ollama.ai/... 为 Ollama 模型）
        #   files/<域名>/...    文件制品
        # 命名空间里自己推送的私有 / 业务镜像（无域名前缀）绝不能出现在公开清单里。
        kind, rest = "image", name
        if name.startswith("files/"):
            kind, rest = "file", name[len("files/"):]
        elif name.startswith("models/huggingface.co/"):  # models/<域名>/...  HuggingFace 模型
            kind, rest = "hf", name[len("models/"):]
        host = rest.split("/", 1)[0]
        if "/" not in rest or not ("." in host or ":" in host) or not r.get("is_public"):
            continue
        if kind == "image" and host == OLLAMA_HOST:
            kind = "model"
        tags = sorted(r.get("tags") or [], reverse=True)
        size = int(r.get("size") or 0)
        if kind == "hf":  # 分支名与提交 sha 指向同一版本，SWR 的数值会重复计算
            size = revision_size(registry, f"{namespace}/{name}", tags) or size
        items.append({
            "kind": kind,
            "source": rest,
            "target": f"{registry}/{namespace}/{name}",
            "tags": tags,
            "public": True,
            "downloads": int(r.get("num_download") or 0),
            "size": size,
            "updated": str(r.get("updated") or r.get("updated_at") or "")[:10],
        })
    items.sort(key=lambda x: (x["kind"], x["source"]))

    with open("images.json", "w", encoding="utf-8") as f:
        json.dump({"registry": registry, "namespace": namespace, "images": items}, f, ensure_ascii=False, indent=1)
        f.write("\n")

    images = [it for it in items if it["kind"] == "image"]
    models = [it for it in items if it["kind"] == "model"]
    files = [it for it in items if it["kind"] == "file"]
    hfs = [it for it in items if it["kind"] == "hf"]
    groups = defaultdict(list)
    for it in images:
        groups[it["source"].split("/", 1)[0]].append(it)
    now = datetime.now(timezone.utc).strftime("%Y-%m-%d %H:%M UTC")
    new_issue = "https://github.com/sreyun/docker-registry-mirrors/issues/new?template="

    def tag_cell(tags, limit=8):
        return " ".join(f"`{t}`" for t in tags[:limit]) + (f" 等 {len(tags)} 个" if len(tags) > limit else "")

    def row(it, label=None):
        return f"| `{label or it['source']}` | {tag_cell(it['tags'])} | {human(it['size'])} | {it['downloads']} | {it['updated']} |"

    header = ["| 名称 | 标签 | 大小 | 拉取次数 | 更新 |", "|---|---|---|---|---|"]
    lines = [
        "# 已同步清单",
        "",
        f"> 由工作流自动生成，请勿手动编辑 · 镜像 **{len(images)}** 个 · Ollama 模型 **{len(models)}** 个 · HuggingFace 模型 **{len(hfs)}** 个 · 文件仓库 **{len(files)}** 个 · 更新于 {now}",
        "",
        "按 `Ctrl + F` 搜索。没有找到？"
        f"[同步镜像 / Ollama 模型]({new_issue}sync-image.yml) · [同步 HuggingFace 模型]({new_issue}sync-model.yml) · "
        f"[同步文件]({new_issue}sync-file.yml)",
        "",
        "- [容器镜像](#容器镜像)",
        "- [Ollama 模型](#ollama-模型)",
        "- [HuggingFace 模型（vLLM）](#huggingface-模型vllm)",
        "- [文件（GitHub Release）](#文件github-release)",
        "",
        "## 容器镜像",
        "",
        f"拉取：`docker pull {registry}/{namespace}/<名称>:<标签>`",
        "",
    ]
    for reg in sorted(groups, key=lambda g: (-len(groups[g]), g)):
        lines += [f"### {reg}（{len(groups[reg])}）", "", *header, *(row(it) for it in groups[reg]), ""]

    lines += ["## Ollama 模型", "",
              "下载：`curl -fsSL https://cdn.jsdelivr.net/gh/sreyun/docker-registry-mirrors@main/tools/ollama-pull.sh | bash -s -- <模型>:<标签>`，然后 `ollama run <模型>:<标签>`", ""]
    if models:
        lines += [*header, *(row(it, it["source"].split("/", 1)[1].removeprefix("library/")) for it in models), ""]
    else:
        lines += ["暂无。", ""]

    lines += ["## HuggingFace 模型（vLLM）", "",
              "下载：`curl -fsSL https://cdn.jsdelivr.net/gh/sreyun/docker-registry-mirrors@main/tools/hf-pull.sh | bash -s -- <组织>/<模型>`，"
              "然后 `vllm serve ./<模型>`。标签为分支名与完整提交 sha。", ""]
    if hfs:
        lines += [*header, *(row(it, it["source"].split("/", 1)[1]) for it in hfs), ""]
    else:
        lines += ["暂无。", ""]

    lines += ["## 文件（GitHub Release）", "",
              "下载：`curl -fsSL https://cdn.jsdelivr.net/gh/sreyun/docker-registry-mirrors@main/tools/file-pull.sh | bash -s -- <GitHub 下载地址>`。"
              "标签格式为 `<Release 标签>__<文件名>`。", ""]
    if files:
        lines += ["| 仓库 | 已同步文件 | 大小 | 下载次数 | 更新 |", "|---|---|---|---|---|",
                  *(row(it) for it in files), ""]
    else:
        lines += ["暂无。", ""]

    with open("IMAGES.md", "w", encoding="utf-8") as f:
        f.write("\n".join(lines))
    print(f"{len(images)} images, {len(models)} ollama, {len(hfs)} hf, {len(files)} file repos")


if __name__ == "__main__":
    main()
