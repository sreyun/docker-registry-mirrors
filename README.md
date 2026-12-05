# 🐳 Docker Registry Mirrors

> **海外资源 → 华为云 SWR 同步服务**：提一个 Issue，几分钟后即可在国内高速、免登录获取：
>
> - 🐳 **容器镜像**：Docker Hub / GHCR / GCR / Quay / registry.k8s.io 等，支持多架构
> - 🦙 **Ollama 模型**：qwen3、gpt-oss、deepseek-r1 等，一行命令下载后直接 `ollama run`
> - 🤗 **HuggingFace 模型**：下载后直接 `vllm serve`，配合同步好的 vLLM 镜像即可在国内部署推理服务
> - 📦 **GitHub Release 文件**：kubectl 插件、k9s、各种 CLI 工具的安装包

<div align="center">

[![GitHub stars](https://img.shields.io/github/stars/sreyun/docker-registry-mirrors?style=for-the-badge&logo=github)](https://github.com/sreyun/docker-registry-mirrors/stargazers)
[![GitHub forks](https://img.shields.io/github/forks/sreyun/docker-registry-mirrors?style=for-the-badge&logo=github)](https://github.com/sreyun/docker-registry-mirrors/network/members)
[![Synced](https://img.shields.io/github/issues-search/sreyun/docker-registry-mirrors?query=label%3A%22sync%20image%20succeeded%22%2C%22sync%20file%20succeeded%22&style=for-the-badge&label=已同步&color=success)](IMAGES.md)
[![License](https://img.shields.io/github/license/sreyun/docker-registry-mirrors?style=for-the-badge&color=blue)](LICENSE)
[![GitHub Sponsors](https://img.shields.io/badge/Sponsor-%E2%9D%A4%EF%B8%8F-EA4AAA?style=for-the-badge&logo=github-sponsors)](https://github.com/sponsors/sreyun)
[![YouTube](https://img.shields.io/badge/YouTube-%E2%96%B6%EF%B8%8F-FF0000?style=for-the-badge&logo=youtube)](https://youtube.com/@sreyun-dev)

</div>

---

## 📑 目录

- [它是怎么工作的](#-它是怎么工作的)
- [快速开始：拉取已同步的镜像](#-快速开始拉取已同步的镜像)
- [命令行工具 swr-mirror](#-命令行工具-swr-mirror)
- [请求同步新镜像](#-请求同步新镜像)
- [Ollama 模型](#-ollama-模型)
- [HuggingFace 模型（vLLM）](#-huggingface-模型vllm)
- [GitHub Release 文件](#-github-release-文件)
- [在 Kubernetes / Compose 中使用](#-在-kubernetes--compose-中使用)
- [Fork 部署你自己的同步服务](#-fork-部署你自己的同步服务)
- [自建实时镜像代理](#-自建实时镜像代理)
- [常见问题](#-常见问题)
- [贡献与支持](#-贡献)

---

## 🧭 它是怎么工作的

```
  你                GitHub Issue / Actions               华为云 SWR（上海）
  │  标题填镜像名  ──▶  校验镜像名与权限                         │
  │                    skopeo copy（全部架构，保留摘要）  ──▶  swr.cn-east-3.myhuaweicloud.com/sreyun/<原镜像名>
  │  ◀── 自动回复拉取命令、架构、大小、摘要 ── 设为公开 ─────────┘
  ▼
  docker pull swr.cn-east-3.myhuaweicloud.com/sreyun/<原镜像名>   # 国内直连，免登录
```

- **地址规则固定**：`swr.cn-east-3.myhuaweicloud.com/sreyun/` + 带域名的原镜像名。
- **与源镜像摘要一致**（`--preserve-digests`），可放心用 `@sha256:` 固定版本。
- **默认同步全部架构**（amd64 / arm64 …），目标已存在相同摘要时自动跳过。

---

## 🚀 快速开始：拉取已同步的镜像

在原镜像名前加上 `swr.cn-east-3.myhuaweicloud.com/sreyun/`，并把域名写完整（Docker Hub 官方镜像要补 `docker.io/library/`）：

| 原镜像 | 国内地址 |
|--------|----------|
| `nginx:1.27` | `swr.cn-east-3.myhuaweicloud.com/sreyun/docker.io/library/nginx:1.27` |
| `vllm/vllm-openai:latest` | `swr.cn-east-3.myhuaweicloud.com/sreyun/docker.io/vllm/vllm-openai:latest` |
| `ghcr.io/owner/app:v1` | `swr.cn-east-3.myhuaweicloud.com/sreyun/ghcr.io/owner/app:v1` |
| `registry.k8s.io/pause:3.9` | `swr.cn-east-3.myhuaweicloud.com/sreyun/registry.k8s.io/pause:3.9` |

```bash
docker pull swr.cn-east-3.myhuaweicloud.com/sreyun/docker.io/vllm/vllm-openai:latest
# 可选：改回原名，方便沿用现有脚本 / compose 文件
docker tag  swr.cn-east-3.myhuaweicloud.com/sreyun/docker.io/vllm/vllm-openai:latest vllm/vllm-openai:latest
```

> 🔎 **是否已同步？** 打开 [已同步清单 IMAGES.md](IMAGES.md)（镜像、Ollama / HuggingFace 模型、文件），按 `Ctrl + F` 搜索（清单从 SWR 自动生成，每次同步后刷新）；没有就按下一节提交。脚本 / 工具可以读取机器可读版 [images.json](images.json)。

---

## 🧰 命令行工具 swr-mirror

一个不依赖任何运行环境的单文件程序，把下载镜像、模型、文件和提交同步请求都集中到一个命令里，Windows / Linux / macOS 通用。

**安装**

```powershell
# Windows（无需管理员权限，装到用户目录并加入 PATH）
irm https://cdn.jsdelivr.net/gh/sreyun/docker-registry-mirrors@main/tools/install.ps1 | iex
```

```bash
# Linux / macOS（装到 /usr/local/bin）
curl -fsSL https://cdn.jsdelivr.net/gh/sreyun/docker-registry-mirrors@main/tools/install.sh | bash
```

安装脚本优先从国内镜像仓库下载，并校验 sha256。也可以在 [Releases](https://github.com/sreyun/docker-registry-mirrors/releases) 下载安装包：Windows 的 `.msi`（安装到 Program Files 并加入系统 PATH）或 `.zip`，Linux 的 `.deb` / `.rpm` / `.apk`，以及各平台的 `.tar.gz`。

**用法**

| 命令 | 作用 |
|------|------|
| `swr-mirror image nginx:1.27` | 拉取已同步的镜像并改回原名（自动选择 docker / podman / nerdctl） |
| `swr-mirror ollama qwen3:0.6b` | 下载 Ollama 模型到本机模型目录，之后直接 `ollama run`；没同步时改从 Ollama 官方仓库下载 |
| `swr-mirror hf Qwen/Qwen3-0.6B` | 下载 HuggingFace 模型目录，之后直接 `vllm serve`；依次尝试镜像仓库 → ModelScope → hf-mirror.com |
| `swr-mirror file <GitHub Release 地址>` | 下载 Release 文件；没同步时直接从 GitHub 下载 |
| `swr-mirror search vllm` | 搜索已同步的镜像、模型与文件 |
| `swr-mirror request <名称或地址>...` | 在浏览器中打开已填好标题的同步请求，自动选择模板 |

- **多源回退**：已同步的内容优先从国内镜像仓库下载，并逐个校验 sha256；没同步的自动换下一个来源，不用等同步。`--source` 可以指定只用某个来源，例如 `--source modelscope`。
- **下载更稳更快**：大文件分段并行下载（`-c` 设置连接数，默认 4），`hf` 还会同时下载多个文件（`-j`，默认 3）。中断后重新运行会断点续传；只对网络中断、超时、429、5xx 这类临时错误按指数退避重试。
- HuggingFace 地址默认 `https://hf-mirror.com`，可以用 `--hf-endpoint` 或环境变量 `HF_ENDPOINT` 修改；受限（gated）模型可以设置 `HF_TOKEN`。
- `--mirror <域名>/<命名空间>`（或环境变量 `SWR_MIRROR`）切换到你 Fork 后自己的镜像仓库。认证走标准 Registry 流程，不绑定华为云。
- 下面各节里的 `curl ... | bash` 脚本仍然可用，适合不想安装程序的场景。

---

## 📥 请求同步新镜像

### 方式一：提交 Issue（推荐）

1. 打开 [Sync Image 模板](https://github.com/sreyun/docker-registry-mirrors/issues/new?template=sync-image.yml)
2. **标题**填镜像名，多个用逗号或空格分隔（一次最多 20 个），例如：
   ```
   docker.io/vllm/vllm-openai:latest, ghcr.io/owner/app:v1
   ```
3. 提交后 Actions 自动同步，完成后在 Issue 下回复拉取命令并关闭 Issue。

**镜像名规则**

- 省略域名默认 `docker.io`，省略标签默认 `latest`；官方镜像可只写 `nginx:1.27`。
- Docker Hub **非官方镜像必须写「用户名/镜像名」**：✅ `docker.io/vllm/vllm-openai:qwen4` ❌ `docker.io/vllm-openai:qwen4`。
- 支持 `@sha256:` 摘要；私有镜像（需要登录才能拉取）无法同步。

**失败重试 / 代为同步**：在 Issue 下评论 `/retry`（或 `/sync`），会按 Issue **当前标题**重新同步。镜像名写错时，先修改标题再评论即可，不用新建 Issue。

> 🔒 为防止滥用，Issue 同步目前只对仓库成员开放（仓库变量 `ALLOW_PUBLIC_SYNC=true` 可开放给所有人，此时 `/retry` 也只允许 Issue 作者本人使用）。其他用户提交的 Issue 会被自动关闭，可在 Issue 下留言说明用途，维护者评论 `/sync` 即可代为同步。

### 方式二：手动运行工作流（维护者，适合批量 / 超大镜像）

```bash
gh workflow run target-image-sync.yml -R sreyun/docker-registry-mirrors \
  -f images='docker.io/vllm/vllm-openai:latest ghcr.io/owner/app:v1'

# 超大镜像只需要 x86 时，只同步 linux/amd64：
gh workflow run target-image-sync.yml -R sreyun/docker-registry-mirrors \
  -f images='docker.io/vllm/vllm-openai:latest' -f multi_arch=false
```

结果写在该次运行的 Summary 页面。

---

## 🦙 Ollama 模型

模型和镜像走同一个 [Sync Image 模板](https://github.com/sreyun/docker-registry-mirrors/issues/new?template=sync-image.yml)，标题写模型地址即可：

```
registry.ollama.ai/library/qwen3:0.6b
```

也可以直接粘贴网页地址 `ollama.com/library/qwen3:0.6b`，官方模型省略 `library/` 也行。

同步完成后在国内下载并运行：

```bash
curl -fsSL https://cdn.jsdelivr.net/gh/sreyun/docker-registry-mirrors@main/tools/ollama-pull.sh | bash -s -- qwen3:0.6b
ollama run qwen3:0.6b
```

- 脚本用 `curl` 匿名下载模型文件，校验 sha256 后放进本机 Ollama 模型目录（`$OLLAMA_MODELS` 或 `~/.ollama/models`），模型名、摘要都和官方一致。
- Ollama 以 Linux 服务运行时，模型目录在 `/usr/share/ollama/.ollama/models` 且归 `ollama` 用户所有，请用 `sudo -u ollama bash -s -- qwen3:0.6b` 代替上面的 `bash -s -- qwen3:0.6b`。
- 为什么不能直接 `ollama pull swr...`：Ollama 客户端换取 token 时会带上自己的签名，SWR 不认，会返回 401。

---

## 🤗 HuggingFace 模型（vLLM）

用 [Sync Model 模板](https://github.com/sreyun/docker-registry-mirrors/issues/new?template=sync-model.yml) 同步，标题写模型名（也可以直接粘贴模型页网址）：

```
huggingface.co/Qwen/Qwen3-0.6B
```

同步完成后下载并用 vLLM 启动：

```bash
# 下载到 ./Qwen3-0.6B（断点续传，逐个校验 sha256；需要 curl 与 python3）
curl -fsSL https://cdn.jsdelivr.net/gh/sreyun/docker-registry-mirrors@main/tools/hf-pull.sh | bash -s -- Qwen/Qwen3-0.6B

# 本机 vLLM
vllm serve ./Qwen3-0.6B --served-model-name Qwen/Qwen3-0.6B

# 或者用同步好的 vLLM 镜像（先用 Sync Image 同步需要的 vllm/vllm-openai 标签）
docker run --gpus all -p 8000:8000 -v "$PWD/Qwen3-0.6B:/models/Qwen3-0.6B" \
  swr.cn-east-3.myhuaweicloud.com/sreyun/docker.io/vllm/vllm-openai:latest \
  --model /models/Qwen3-0.6B --served-model-name Qwen/Qwen3-0.6B
```

- 每个文件作为一层存进 `swr.cn-east-3.myhuaweicloud.com/sreyun/models/huggingface.co/<组织>/<模型>`（小写），标签是分支名和完整提交 sha；固定版本时写 `Qwen/Qwen3-0.6B@<提交 sha>`。
- 同步时逐个文件流式上传，大文件按 HuggingFace 提供的 sha256 断点续传：中断后评论 `/retry`，已上传的文件会跳过。
- 单个模型默认不超过 40 GB（仓库变量 `HF_MAX_GB` 可调），一次最多 3 个；受限（gated）和私有模型无法同步。
- 下载下来的就是普通模型目录，Transformers、SGLang、llama.cpp 转换脚本等同样可用。
- 也可以用国内现成的源：vLLM 设置 `VLLM_USE_MODELSCOPE=True` 从 [ModelScope](https://modelscope.cn/) 下载，或设置 `HF_ENDPOINT=https://hf-mirror.com`。

---

## 📦 GitHub Release 文件

国内下载 `github.com/.../releases/download/...` 很慢，可以用 [Sync File 模板](https://github.com/sreyun/docker-registry-mirrors/issues/new?template=sync-file.yml) 同步，标题写下载地址（一次最多 10 个，单个不超过 2 GiB）：

```
https://github.com/derailed/k9s/releases/download/v0.32.5/k9s_Linux_amd64.tar.gz
```

同步完成后，把原来的下载地址交给脚本即可：

```bash
curl -fsSL https://cdn.jsdelivr.net/gh/sreyun/docker-registry-mirrors@main/tools/file-pull.sh | \
  bash -s -- https://github.com/derailed/k9s/releases/download/v0.32.5/k9s_Linux_amd64.tar.gz
```

- 文件以 OCI 制品存放在 `swr.cn-east-3.myhuaweicloud.com/sreyun/files/github.com/<用户>/<仓库>:<标签>__<文件名>`，脚本会校验 sha256。
- 不想用脚本也可以：机器人回复里附有纯 `curl` 命令，或者用 `oras pull`。
- 维护者手动批量同步：`gh workflow run file-sync.yml -R sreyun/docker-registry-mirrors -f urls='<地址1> <地址2>'`（一次最多 100 个，已同步过的地址直接复用）。
- **程序集成**：地址规则固定且可离线计算（见 `tools/file-pull.sh`），清单 `layers` 中唯一的 `application/octet-stream` 层摘要即文件 sha256，可直接用于校验。文件层下载会 302 到有效期约 1 分钟的对象存储预签名地址，请在下载前再换取，不要缓存跳转地址。部署平台可据此在外部下载源之前优先使用这里同步的文件，未同步时再回退原地址。
- pip / npm / apt / Maven 等包请直接用国内现成的源，例如 [清华 TUNA](https://mirrors.tuna.tsinghua.edu.cn/)、[阿里云](https://developer.aliyun.com/mirror/)、[中科大](https://mirrors.ustc.edu.cn/)。

---

## ☸️ 在 Kubernetes / Compose 中使用

```yaml
# docker-compose.yaml
services:
  vllm:
    image: swr.cn-east-3.myhuaweicloud.com/sreyun/docker.io/vllm/vllm-openai:latest
```

```bash
# 批量替换 K8s 清单中的镜像前缀（示例：quay.io 与 ghcr.io）
sed -E -i 's#image: (quay\.io|ghcr\.io)/#image: swr.cn-east-3.myhuaweicloud.com/sreyun/\1/#' install.yaml
```

> 本服务是**按需同步**，不是实时代理，因此**不能**写进 `daemon.json` 的 `registry-mirrors`。需要透明代理请看 [自建实时镜像代理](#-自建实时镜像代理)。

---

## 🍴 Fork 部署你自己的同步服务

想同步到自己的华为云账号（不受成员限制、自定义命名空间）：

1. Fork 本仓库，在华为云 [SWR 控制台](https://console.huaweicloud.com/swr/) 创建组织（即命名空间）。
2. 在 **Settings → Secrets and variables → Actions** 中添加：

   | 名称 | 类型 | 说明 |
   |------|------|------|
   | `HW_ACCESS_KEY` | Secret | 华为云 AK（建议使用仅有 SWR 权限的 IAM 子用户） |
   | `HW_SECRET_KEY` | Secret | 华为云 SK；登录密码运行时由 AK/SK 计算，无需另存 |
   | `REGISTRY` | Secret | 如 `swr.cn-east-3.myhuaweicloud.com` |
   | `NAMESPACE` | Secret | SWR 组织名，如 `sreyun` |
   | `ALLOW_PUBLIC_SYNC` | Variable（可选） | 设为 `true` 允许任何人通过 Issue 触发同步 |

3. 在 **Issues → Labels** 中创建标签 `sync image`、`sync image succeeded`、`sync image failure`，以及 `sync file`、`sync model` 两组对应的 `succeeded` / `failure` 标签。可选变量 `HF_MAX_GB` 设置单个 HuggingFace 模型的大小上限（默认 40）。
4. 用 Sync Image 模板提一个 Issue 测试。

**仓库结构**

| 路径 | 作用 |
|------|------|
| `.github/workflows/target-image-sync.yml` | 镜像与 Ollama 模型同步（Issue / `/retry` 评论 / 手动触发） |
| `.github/workflows/file-sync.yml` | GitHub Release 文件同步（Issue / `/retry` 评论 / 手动触发） |
| `.github/workflows/hf-sync.yml` | HuggingFace 模型同步（Issue / `/retry` 评论 / 手动触发） |
| `.github/workflows/update-index.yml` | 同步完成后从 SWR 生成 `IMAGES.md` 与 `images.json` |
| `.github/scripts/sync-image.sh` | 镜像名校验、skopeo / oras 复制、设为公开、回复结果 |
| `.github/scripts/sync-file.sh` | 下载地址校验、下载并 oras push、回复下载命令 |
| `.github/scripts/sync-hf.sh` | HF 模型逐文件流式同步、生成 CNCF ModelPack 清单（swr-mirror modelpack）、断点续传 |
| `.github/scripts/common.sh` | 两个同步脚本共用的回复、权限、关闭 issue 等函数 |
| `.github/scripts/swr-login.sh` | 由 AK/SK 计算 SWR 长期登录凭据并登录 |
| `.github/scripts/manifest_info.py` | 解析架构列表与镜像大小，用于回复 |
| `.github/scripts/build-index.py` | 调用 SWR API 生成已同步清单（只收录同步来的公开内容） |
| `.github/scripts/install-tools.sh` | 安装 skopeo、oras（校验 sha256）与华为云 CLI |
| `.github/workflows/batch-sync.yml`、`.github/sync-lists/` | 按列表文件批量同步（默认 KubeSphere v4.1.3 全套镜像，手动触发） |
| `tools/ollama-pull.sh` | 客户端：从 SWR 下载 Ollama 模型到本机 |
| `tools/file-pull.sh` | 客户端：从 SWR 下载已同步的 GitHub Release 文件 |
| `tools/hf-pull.sh` | 客户端：从 SWR 下载 HuggingFace 模型并还原成模型目录 |
| `cmd/swr-mirror/`、`internal/` | 命令行工具 swr-mirror（Go，仅依赖标准库） |
| `.goreleaser.yaml`、`packaging/windows/` | 打包配置：zip / tar.gz / deb / rpm / apk 与 MSI |
| `.github/workflows/release.yml` | 推送 `v*` 标签时构建并发布安装包，同步到国内镜像仓库 |
| `.github/workflows/go-ci.yml` | Go 代码的 vet、测试与交叉编译检查 |
| `tools/install.sh`、`tools/install.ps1` | 一行命令安装 swr-mirror |
| `dockerproxy/` | 自建实时镜像代理的部署文档 |

---

## 🏗️ 自建实时镜像代理

如果需要像 `registry-mirrors` 那样**透明加速、无需逐个同步**，可以用一台海外服务器 + 域名，基于 [crproxy](https://github.com/DaoCloud/crproxy) 自建代理，详见 [dockerproxy/README.md](dockerproxy/README.md)。

---

## ❓ 常见问题

<details>
<summary><b>Q1：以前的 <code>kubesre.xyz</code> 加速地址还能用吗？</b></summary>

不能。该域名已失效，现在解析到域名停放页面。**请立刻从 `/etc/docker/daemon.json` 的 `registry-mirrors` 中删除**，否则不仅拉取失败，域名一旦被他人注册还可能返回不可信的镜像。请改用本项目的 SWR 同步地址，或自建代理。
</details>

<details>
<summary><b>Q2：同步失败怎么办？</b></summary>

机器人会在 Issue 中说明原因，常见的有：
- **标签不存在**：到源仓库核对标签拼写。
- **找不到官方镜像**：Docker Hub 非官方镜像要写成「用户名/镜像名」。
- **私有镜像**：需要登录才能拉取的镜像无法同步。

修正 Issue 标题后评论 `/retry` 即可重试。
</details>

<details>
<summary><b>Q3：服务稳定吗？可以用于生产吗？</b></summary>

镜像存放在华为云 SWR，拉取速度和稳定性取决于 SWR 本身，一般足以支撑开发与测试。生产环境建议 [Fork 一份](#-fork-部署你自己的同步服务) 同步到自己的账号，或者把镜像再推到自有仓库，避免依赖公益服务。
</details>

<details>
<summary><b>Q4：镜像会随上游更新吗？</b></summary>

不会自动更新。`latest` 等可变标签只反映同步那一刻的内容；需要最新版本时重新提交同步即可（摘要相同时会自动跳过）。
</details>

<details>
<summary><b>Q5：其他可用的国内镜像方案？</b></summary>

- [DaoCloud public-image-mirror](https://github.com/DaoCloud/public-image-mirror)
- [自建实时代理](dockerproxy/README.md)
</details>

---

## 🎬 视频教程

📺 订阅 **[@sreyun-dev](https://youtube.com/@sreyun-dev)**，第一集《5 分钟解决 Docker 镜像拉取问题》即将发布，后续内容包括：

- 🤖 AI 开发工具教程　🐳 Docker / K8s 实战　☁️ 云原生技术分享　💻 DevOps 最佳实践

---

## 🤝 贡献

欢迎提交 Issue 和 Pull Request：

1. Fork 本仓库并创建分支：`git checkout -b feature/xxx`
2. 提交改动：`git commit -m 'feat: xxx'`
3. 推送并发起 Pull Request

修改脚本时请保持「外部输入只经环境变量读取、严格正则校验」的安全约定（见 `sync-image.sh` 头部注释）。

---

## ❤️ 支持这个项目

- ⭐ **Star 本项目**：你的 Star 是最大的鼓励！
- 💖 **[GitHub Sponsors](https://github.com/sponsors/sreyun)**：赞助服务器与存储费用，支持持续维护。
- 📧 **商业合作**：企业定制需求请联系 bigdatasafe@gmail.com

---

## 📄 许可证与致谢

本项目采用 [MIT License](LICENSE)，源自 [kubesre/docker-registry-mirrors](https://github.com/kubesre/docker-registry-mirrors)。感谢 [skopeo](https://github.com/containers/skopeo)、[crproxy](https://github.com/DaoCloud/crproxy)、[DaoCloud public-image-mirror](https://github.com/DaoCloud/public-image-mirror) 等项目。

<div align="center">

**Made with ❤️ by [Eason (sreyun)](https://github.com/sreyun)**

[🐙 GitHub](https://github.com/sreyun) | [📧 Email](mailto:bigdatasafe@gmail.com) | [📺 YouTube](https://youtube.com/@sreyun-dev) | [💖 Sponsor](https://github.com/sponsors/sreyun)

</div>
