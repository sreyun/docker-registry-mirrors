# 已同步清单

> 由工作流自动生成，请勿手动编辑 · 镜像 **31** 个 · Ollama 模型 **1** 个 · HuggingFace 模型 **1** 个 · 文件仓库 **17** 个 · 更新于 2026-12-05 16:43 UTC

按 `Ctrl + F` 搜索。没有找到？[同步镜像 / Ollama 模型](https://github.com/sreyun/docker-registry-mirrors/issues/new?template=sync-image.yml) · [同步 HuggingFace 模型](https://github.com/sreyun/docker-registry-mirrors/issues/new?template=sync-model.yml) · [同步文件](https://github.com/sreyun/docker-registry-mirrors/issues/new?template=sync-file.yml)

- [容器镜像](#容器镜像)
- [Ollama 模型](#ollama-模型)
- [HuggingFace 模型（vLLM）](#huggingface-模型vllm)
- [文件（GitHub Release）](#文件github-release)

## 容器镜像

拉取：`docker pull swr.cn-east-3.myhuaweicloud.com/sreyun/<名称>:<标签>`

### docker.io（25）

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
| `docker.io/library/busybox` | `1.37` `1.36` | 33 MB | 16 | 2026-12-05 |
| `docker.io/library/mysql` | `8.4` `5.7.44` | 608 MB | 0 | 2026-12-05 |
| `docker.io/library/nginx` | `1.27` | 544 MB | 0 | 2026-12-05 |
| `docker.io/linuxserver/nginx` | `amd64-1.28.0` | 56 MB | 0 | 2026-12-05 |
| `docker.io/mysql` | `5.7.44` `5.7.43` `5.7.42` `5.7.41` | 580 MB | 2 | 2025-08-22 |
| `docker.io/nginx` | `stable-alpine3.21-perl` `latest` | 89 MB | 1 | 2026-02-25 |
| `docker.io/nginxinc/nginx-unprivileged` | `1.19-alpine` | 64 MB | 0 | 2026-12-05 |
| `docker.io/node` | `22-alpine` `20-alpine` | 101 MB | 164 | 2026-07-16 |
| `docker.io/p3terx/aria2-pro` | `latest` | 12 MB | 3 | 2026-09-21 |
| `docker.io/postgres` | `18-alpine` | 114 MB | 4 | 2026-07-10 |
| `docker.io/rustfs/rustfs` | `latest` | 133 MB | 1 | 2026-12-05 |
| `docker.io/uozi/nginx-ui` | `latest` | 110 MB | 1 | 2025-11-11 |
| `docker.io/victoriametrics/victoria-metrics` | `latest` | 17 MB | 4 | 2026-07-10 |
| `docker.io/vllm/vllm-openai` | `v0.28.0-cu129` `v0.11.2` `qwen4-x86_64-cu132` `qwen38` `latest` | 46.9 GB | 5 | 2026-12-05 |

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
| `smollm` | `135m` | 87 MB | 7 | 2026-12-05 |

## HuggingFace 模型（vLLM）

下载：`curl -fsSL https://cdn.jsdelivr.net/gh/sreyun/docker-registry-mirrors@main/tools/hf-pull.sh | bash -s -- <组织>/<模型>`，然后 `vllm serve ./<模型>`。标签为分支名与完整提交 sha。

| 名称 | 标签 | 大小 | 拉取次数 | 更新 |
|---|---|---|---|---|
| `qwen/qwen3-0.6b` | `main` `c1899de289a04d12100db370d81485cdf75e47ca` | 1.4 GB | 24 | 2026-12-05 |

## 文件（GitHub Release）

下载：`curl -fsSL https://cdn.jsdelivr.net/gh/sreyun/docker-registry-mirrors@main/tools/file-pull.sh | bash -s -- <GitHub 下载地址>`。标签格式为 `<Release 标签>__<文件名>`。

| 仓库 | 已同步文件 | 大小 | 下载次数 | 更新 |
|---|---|---|---|---|
| `github.com/adoptium/temurin17-binaries` | `jdk-17.0.13-2B11__OpenJDK17U-jre_x64_linux_hotspot_17.0.13_11.tar.gz` `jdk-17.0.13-2B11__OpenJDK17U-jre_aarch64_linux_hotspot_17.0.13_11.tar.gz` | 87 MB | 2 | 2026-12-05 |
| `github.com/adoptium/temurin8-binaries` | `jdk8u514-b01__OpenJDK8U-jdk_x64_linux_hotspot_8u514b01.tar.gz` `jdk8u514-b01__OpenJDK8U-jdk_aarch64_linux_hotspot_8u514b01.tar.gz` | 197 MB | 3 | 2026-12-05 |
| `github.com/alibaba/nacos` | `2.4.3__nacos-server-2.4.3.tar.gz` | 146 MB | 1 | 2026-12-05 |
| `github.com/aristocratos/btop` | `v1.4.8__btop-x86_64-unknown-linux-musl.tar.gz` `v1.4.8__btop-aarch64-unknown-linux-musl.tar.gz` | 2 MB | 2 | 2026-12-05 |
| `github.com/docker/compose` | `v5.8.0__docker-compose-linux-x86_64` `v5.8.0__docker-compose-linux-aarch64` | 64 MB | 2 | 2026-12-05 |
| `github.com/emqx/emqx` | `v5.8.9__emqx-5.8.9-ubuntu22.04-arm64.tar.gz` `v5.8.9__emqx-5.8.9-ubuntu22.04-amd64.tar.gz` `v5.8.9__emqx-5.8.9-el9-arm64.tar.gz` `v5.8.9__emqx-5.8.9-el9-amd64.tar.gz` `v5.8.9__emqx-5.8.9-el8-arm64.tar.gz` `v5.8.9__emqx-5.8.9-el8-amd64.tar.gz` | 413 MB | 2 | 2026-12-05 |
| `github.com/etcd-io/etcd` | `v3.5.17__etcd-v3.5.17-linux-arm64.tar.gz` `v3.5.17__etcd-v3.5.17-linux-amd64.tar.gz` | 37 MB | 0 | 2026-12-05 |
| `github.com/jqlang/jq` | `jq-1.8.2__jq-linux-amd64` | 2 MB | 10 | 2026-12-05 |
| `github.com/minio/mc` | `RELEASE.2025-08-13T08-35-41Z__mc.linux-arm64.RELEASE.2025-08-13T08-35-41Z` `RELEASE.2025-08-13T08-35-41Z__mc.linux-amd64.RELEASE.2025-08-13T08-35-41Z` | 56 MB | 1 | 2026-12-05 |
| `github.com/minio/minio` | `RELEASE.2022-05-26T05-48-41Z__minio.linux-arm64.RELEASE.2022-05-26T05-48-41Z` `RELEASE.2022-05-26T05-48-41Z__minio.linux-amd64.RELEASE.2022-05-26T05-48-41Z` | 180 MB | 1 | 2026-12-05 |
| `github.com/mongodb-js/mongosh` | `v2.3.7__mongosh-2.3.7-linux-x64.tgz` `v2.3.7__mongosh-2.3.7-linux-arm64.tgz` | 155 MB | 1 | 2026-12-05 |
| `github.com/ncabatoff/process-exporter` | `v0.8.7__process-exporter-0.8.7.linux-arm64.tar.gz` `v0.8.7__process-exporter-0.8.7.linux-amd64.tar.gz` | 8 MB | 0 | 2026-12-05 |
| `github.com/obsidiandynamics/kafdrop` | `4.1.0__kafdrop-4.1.0.jar` | 72 MB | 0 | 2026-12-05 |
| `github.com/opentsdb/opentsdb` | `v2.4.1__opentsdb-2.4.1-1-20210902183110-root.noarch.rpm` | 12 MB | 0 | 2026-12-05 |
| `github.com/prometheus/node_exporter` | `v1.13.1__node_exporter-1.13.1.linux-arm64.tar.gz` `v1.13.1__node_exporter-1.13.1.linux-amd64.tar.gz` | 24 MB | 1 | 2026-12-05 |
| `github.com/prometheus/prometheus` | `v3.16.0__prometheus-3.16.0.linux-arm64.tar.gz` `v3.16.0__prometheus-3.16.0.linux-amd64.tar.gz` | 207 MB | 2 | 2026-12-05 |
| `github.com/sreyun/docker-registry-mirrors` | `v1.1.0__swr-mirror_1.1.0_x86_64.apk` `v1.1.0__swr-mirror_1.1.0_windows_arm64.zip` `v1.1.0__swr-mirror_1.1.0_windows_arm64.msi` `v1.1.0__swr-mirror_1.1.0_windows_amd64.zip` `v1.1.0__swr-mirror_1.1.0_windows_amd64.msi` `v1.1.0__swr-mirror_1.1.0_linux_arm64.tar.gz` `v1.1.0__swr-mirror_1.1.0_linux_amd64.tar.gz` `v1.1.0__swr-mirror_1.1.0_darwin_arm64.tar.gz` 等 15 个 | 39 MB | 4 | 2026-12-05 |
