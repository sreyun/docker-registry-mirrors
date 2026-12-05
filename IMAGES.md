# 已同步清单

> 由工作流自动生成，请勿手动编辑 · 镜像 **27** 个 · Ollama 模型 **1** 个 · HuggingFace 模型 **1** 个 · 文件仓库 **1** 个 · 更新于 2026-12-05 07:52 UTC

按 `Ctrl + F` 搜索。没有找到？[同步镜像 / Ollama 模型](https://github.com/sreyun/docker-registry-mirrors/issues/new?template=sync-image.yml) · [同步 HuggingFace 模型](https://github.com/sreyun/docker-registry-mirrors/issues/new?template=sync-model.yml) · [同步文件](https://github.com/sreyun/docker-registry-mirrors/issues/new?template=sync-file.yml)

- [容器镜像](#容器镜像)
- [Ollama 模型](#ollama-模型)
- [HuggingFace 模型（vLLM）](#huggingface-模型vllm)
- [文件（GitHub Release）](#文件github-release)

## 容器镜像

拉取：`docker pull swr.cn-east-3.myhuaweicloud.com/sreyun/<名称>:<标签>`

### docker.io（21）

| 名称 | 标签 | 大小 | 拉取次数 | 更新 |
|---|---|---|---|---|
| `docker.io/alpine` | `3.20` | 3 MB | 6 | 2026-07-10 |
| `docker.io/docker` | `27-dind` `27-cli` | 199 MB | 4 | 2026-07-22 |
| `docker.io/gitlab/gitlab-ce` | `19.0.2-ce.0` | 1.2 GB | 0 | 2026-06-18 |
| `docker.io/golang` | `1.27-alpine` `1.22-alpine` | 142 MB | 4 | 2026-11-12 |
| `docker.io/grafana/grafana` | `10.4.19` | 120 MB | 1 | 2025-11-21 |
| `docker.io/haxqer/jira` | `10.7.3` | 1.5 GB | 4 | 2025-09-02 |
| `docker.io/henrygd/beszel` | `latest` | 12 MB | 1 | 2025-10-28 |
| `docker.io/hiromuhota/webspoon` | `latest` | 1.1 GB | 1 | 2025-10-24 |
| `docker.io/infiniflow/ragflow` | `v0.26.1` | 3.3 GB | 0 | 2026-06-29 |
| `docker.io/jc21/nginx-proxy-manager` | `latest` | 363 MB | 1 | 2025-11-11 |
| `docker.io/justsong/one-api` | `latest` | 25 MB | 0 | 2026-07-31 |
| `docker.io/library/busybox` | `1.37` `1.36` | 33 MB | 3 | 2026-12-05 |
| `docker.io/mysql` | `5.7.44` `5.7.43` `5.7.42` `5.7.41` | 580 MB | 2 | 2025-08-22 |
| `docker.io/nginx` | `stable-alpine3.21-perl` `latest` | 89 MB | 1 | 2026-02-25 |
| `docker.io/node` | `22-alpine` `20-alpine` | 101 MB | 164 | 2026-07-16 |
| `docker.io/p3terx/aria2-pro` | `latest` | 12 MB | 3 | 2026-09-21 |
| `docker.io/postgres` | `18-alpine` | 114 MB | 4 | 2026-07-10 |
| `docker.io/rustfs/rustfs` | `latest` | 133 MB | 0 | 2026-12-05 |
| `docker.io/uozi/nginx-ui` | `latest` | 110 MB | 1 | 2025-11-11 |
| `docker.io/victoriametrics/victoria-metrics` | `latest` | 17 MB | 4 | 2026-07-10 |
| `docker.io/vllm/vllm-openai` | `v0.28.0-cu129` `v0.11.2` `qwen4-x86_64-cu132` `qwen38` `latest` | 46.9 GB | 2 | 2026-12-05 |

### ghcr.io（5）

| 名称 | 标签 | 大小 | 拉取次数 | 更新 |
|---|---|---|---|---|
| `ghcr.io/1186258278/openclaw-zh` | `latest` | 1.2 GB | 3 | 2026-02-25 |
| `ghcr.io/kafbat/kafka-ui` | `latest` | 213 MB | 1 | 2026-05-26 |
| `ghcr.io/nezhahq/nezha` | `v1.14.9` | 30 MB | 1 | 2025-10-28 |
| `ghcr.io/open-webui/open-webui` | `latest` | 1.4 GB | 0 | 2025-12-10 |
| `ghcr.io/tapdata/tapdata` | `latest` | 2.1 GB | 4 | 2026-07-03 |

### gcr.io（1）

| 名称 | 标签 | 大小 | 拉取次数 | 更新 |
|---|---|---|---|---|
| `gcr.io/distroless/static-debian12` | `nonroot` | 702 KB | 1 | 2026-11-12 |

## Ollama 模型

下载：`curl -fsSL https://cdn.jsdelivr.net/gh/sreyun/docker-registry-mirrors@main/tools/ollama-pull.sh | bash -s -- <模型>:<标签>`，然后 `ollama run <模型>:<标签>`

| 名称 | 标签 | 大小 | 拉取次数 | 更新 |
|---|---|---|---|---|
| `smollm` | `135m` | 87 MB | 2 | 2026-12-05 |

## HuggingFace 模型（vLLM）

下载：`curl -fsSL https://cdn.jsdelivr.net/gh/sreyun/docker-registry-mirrors@main/tools/hf-pull.sh | bash -s -- <组织>/<模型>`，然后 `vllm serve ./<模型>`。标签为分支名与完整提交 sha。

| 名称 | 标签 | 大小 | 拉取次数 | 更新 |
|---|---|---|---|---|
| `qwen/qwen3-0.6b` | `main` `c1899de289a04d12100db370d81485cdf75e47ca` | 2.8 GB | 6 | 2026-12-05 |

## 文件（GitHub Release）

下载：`curl -fsSL https://cdn.jsdelivr.net/gh/sreyun/docker-registry-mirrors@main/tools/file-pull.sh | bash -s -- <GitHub 下载地址>`。标签格式为 `<Release 标签>__<文件名>`。

| 仓库 | 已同步文件 | 大小 | 下载次数 | 更新 |
|---|---|---|---|---|
| `github.com/jqlang/jq` | `jq-1.8.2__jq-linux-amd64` | 2 MB | 1 | 2026-12-05 |
