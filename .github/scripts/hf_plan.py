#!/usr/bin/env python3
"""HuggingFace 模型同步的辅助脚本。

plan <org/name> <revision> <最大字节数>
    查询 HF API，输出同步计划（制表符分隔）：
      第 1 行：commit <完整提交 sha>
      之后每行：file <路径> <大小> <sha256 或 ->     （小文件 HF 不提供 sha256，用 - 表示）
    失败时把原因写到 stderr 并以非 0 退出。

manifest <commit> <来源 URL> <layers.tsv>
    用 layers.tsv（每行：路径 大小 sha256）生成 OCI 制品清单，输出到 stdout。
"""
import json
import re
import sys
import urllib.error
import urllib.parse
import urllib.request

# 文件路径只允许安全字符，且不能有 .. 段：客户端会按这个路径写盘
PATH_RE = re.compile(r"^[A-Za-z0-9_][A-Za-z0-9._-]*(/[A-Za-z0-9_][A-Za-z0-9._-]*)*$")
EMPTY_CONFIG = {
    "mediaType": "application/vnd.oci.empty.v1+json",
    "digest": "sha256:44136fa355b3678a1146ad16f7e8649e94fb4fc21fe77e8310c060f61caaff8a",
    "size": 2,
    "data": "e30=",
}
ARTIFACT_TYPE = "application/vnd.sreyun.hf-model.v1"


def fail(msg, code=1):
    print(msg, file=sys.stderr)
    sys.exit(code)


def human(n):
    return f"{n / (1 << 30):.1f} GB" if n >= 1 << 30 else f"{n / (1 << 20):.0f} MB"


def plan(repo, rev, max_bytes):
    url = f"https://huggingface.co/api/models/{repo}/revision/{urllib.parse.quote(rev, safe='')}?blobs=true"
    try:
        with urllib.request.urlopen(urllib.request.Request(url, headers={"User-Agent": "registry-mirror-sync"}), timeout=60) as r:
            info = json.load(r)
    except urllib.error.HTTPError as e:
        if e.code in (401, 404):
            fail("模型或版本不存在（也可能是私有模型）：请到 huggingface.co 确认名称与分支。")
        fail(f"查询 HuggingFace 失败：HTTP {e.code}")
    if info.get("private"):
        fail("私有模型无法同步。")
    if info.get("gated"):
        fail("这是需要申请授权的受限（gated）模型，无法匿名下载，不能同步。")
    if info.get("disabled"):
        fail("该模型已被 HuggingFace 禁用。")

    files, total, skipped = [], 0, []
    for s in info.get("siblings", []):
        path = s.get("rfilename", "")
        if path == ".gitattributes":
            continue
        if not PATH_RE.match(path) or ".." in path.split("/"):
            skipped.append(path)
            continue
        # size 与 lfs.size 可能缺失或不一致：取较大者，避免把大模型算成几 MB 而绕过大小上限
        size = max(int(s.get("size") or 0), int((s.get("lfs") or {}).get("size") or 0))
        sha = (s.get("lfs") or {}).get("sha256") or "-"
        if sha != "-" and not re.fullmatch(r"[a-f0-9]{64}", sha):
            sha = "-"
        files.append((path, size, sha))
        total += size
    if not files:
        fail("模型里没有可同步的文件。")
    if total > max_bytes:
        fail(f"模型共 {human(total)}，超过单次同步上限 {human(max_bytes)}。")
    if skipped:
        print("以下文件名含特殊字符，已跳过：" + ", ".join(skipped[:10]), file=sys.stderr)

    print(f"commit\t{info['sha']}")
    for path, size, sha in files:
        print(f"file\t{path}\t{size}\t{sha}")


def manifest(commit, source, layers_tsv):
    layers = []
    with open(layers_tsv, encoding="utf-8") as f:
        for line in f:
            path, size, sha = line.rstrip("\n").split("\t")
            layers.append({
                "mediaType": "application/octet-stream",
                "digest": f"sha256:{sha}",
                "size": int(size),
                "annotations": {"org.opencontainers.image.title": path},
            })
    print(json.dumps({
        "schemaVersion": 2,
        "mediaType": "application/vnd.oci.image.manifest.v1+json",
        "artifactType": ARTIFACT_TYPE,
        "config": EMPTY_CONFIG,
        "layers": layers,
        "annotations": {
            "org.opencontainers.image.source": source,
            "org.opencontainers.image.revision": commit,
        },
    }, separators=(",", ":")))


if __name__ == "__main__":
    cmd = sys.argv[1] if len(sys.argv) > 1 else ""
    if cmd == "plan" and len(sys.argv) == 5:
        plan(sys.argv[2], sys.argv[3], int(sys.argv[4]))
    elif cmd == "manifest" and len(sys.argv) == 5:
        manifest(sys.argv[2], sys.argv[3], sys.argv[4])
    else:
        fail(__doc__, 2)
