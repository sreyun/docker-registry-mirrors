# 🐳 Docker Registry Mirrors

> **把海外的容器镜像、AI 模型和软件包同步到国内**，之后高速、免登录获取：
>
> - 🐳 **容器镜像**：Docker Hub / GHCR / GCR / Quay / registry.k8s.io 等，支持多架构，摘要与源镜像一致
> - 🦙 **Ollama 模型**：qwen3、gpt-oss、deepseek-r1 等，下载后直接 `ollama run`
> - 🤗 **HuggingFace 模型**：下载后直接 `vllm serve`，按 [CNCF ModelPack](https://github.com/modelpack/model-spec) 规范存放，可与 modctl 等工具配合
> - 📦 **GitHub Release 文件**：k9s、kubectl 插件等各种 CLI 工具的安装包
>
> 可以直接使用公共服务（同步到华为云 SWR），也可以 Fork 到自己的云账号，或者用 **docker compose 私有化部署**在公司内网，不依赖 GitHub。目标仓库支持**华为云 SWR、阿里云 ACR、腾讯云 TCR、Harbor** 及任意 OCI 仓库，可以同时同步到多个。

<div align="center">

[![GitHub stars](https://img.shields.io/github/stars/sreyun/docker-registry-mirrors?style=for-the-badge&logo=github)](https://github.com/sreyun/docker-registry-mirrors/stargazers)
[![GitHub forks](https://img.shields.io/github/forks/sreyun/docker-registry-mirrors?style=for-the-badge&logo=github)](https://github.com/sreyun/docker-registry-mirrors/network/members)
[![Synced](https://img.shields.io/github/issues-search/sreyun/docker-registry-mirrors?query=label%3A%22sync%20image%20succeeded%22%2C%22sync%20file%20succeeded%22%2C%22sync%20model%20succeeded%22&style=for-the-badge&label=已同步&color=success)](IMAGES.md)
[![Release](https://img.shields.io/github/v/release/sreyun/docker-registry-mirrors?style=for-the-badge&color=orange)](https://github.com/sreyun/docker-registry-mirrors/releases)
[![License](https://img.shields.io/github/license/sreyun/docker-registry-mirrors?style=for-the-badge&color=blue)](LICENSE)
[![GitHub Sponsors](https://img.shields.io/badge/Sponsor-%E2%9D%A4%EF%B8%8F-EA4AAA?style=for-the-badge&logo=github-sponsors)](https://github.com/sponsors/sreyun)
[![YouTube](https://img.shields.io/badge/YouTube-%E2%96%B6%EF%B8%8F-FF0000?style=for-the-badge&logo=youtube)](https://youtube.com/@sreyun-dev)

</div>

---

## 📑 目录

- [三种用法](#-三种用法)
- [它是怎么工作的](#-它是怎么工作的)
- [快速开始：拉取已同步的镜像](#-快速开始拉取已同步的镜像)
- [命令行工具 swr-mirror](#-命令行工具-swr-mirror)
- [请求同步新镜像](#-请求同步新镜像)
- [Ollama 模型](#-ollama-模型)
- [HuggingFace 模型（vLLM）](#-huggingface-模型vllm)
- [GitHub Release 文件](#-github-release-文件)
- [在 Kubernetes / docker-compose 中引用镜像](#-在-kubernetes--docker-compose-中引用镜像)
- [目标仓库：华为云 / 阿里云 / 腾讯云 / Harbor](#-目标仓库华为云--阿里云--腾讯云--harbor)
- [Fork 部署你自己的同步服务](#-fork-部署你自己的同步服务)
- [私有化部署（docker compose）](#-私有化部署docker-compose)
- [自建实时镜像代理](#-自建实时镜像代理)
- [常见问题](#-常见问题)
- [项目结构](#-项目结构)
- [贡献与支持](#-贡献)

---

## 🧭 三种用法

| | 公共服务 | Fork 到自己的云账号 | docker compose 私有化部署 |
|---|---|---|---|
| **适合** | 个人、开发测试 | 团队，想用自己的命名空间与配额 | 公司内网、需要完全自主可控 |
| **提交同步** | 在本仓库提 Issue | 在你的 Fork 提 Issue | 网页或 `swr-mirror request` |
| **在哪里执行** | GitHub Actions | GitHub Actions | 你自己的服务器（可走代理） |
| **存到哪里** | `swr.cn-east-3.myhuaweicloud.com/sreyun` | 你的华为云 SWR，可同时同步到阿里云 ACR / 腾讯云 TCR / Harbor 等 | 自带的 registry:2，或华为云 / 阿里云 / 腾讯云 / Harbor，可同时多个 |
| **配置目标仓库** | — | `SYNC_TARGETS` 密钥（JSON），`setup-fork.sh --add-targets` 交互生成 | 网页「目标仓库」页面，支持测试连接 |
| **团队功能** | — | — | 同步策略与审批、订阅（新版本自动同步）、漏洞扫描与 SBOM、批量导入清单、企业微信 / 钉钉 / 飞书通知、Prometheus 监控 |
| **需要准备** | 无 | GitHub 账号、华为云 AK/SK | 一台装有 Docker 的服务器 |
| **说明** | [快速开始](#-快速开始拉取已同步的镜像) | [Fork 部署](#-fork-部署你自己的同步服务) | [私有化部署](#-私有化部署docker-compose) |

三种方式的同步逻辑完全相同（执行的是同一套脚本），客户端用法也一样：命令行工具 `swr-mirror` 和各个下载脚本都支持任意镜像仓库。

---

## 🔄 它是怎么工作的

```
  你                GitHub Issue / Actions               华为云 SWR（上海）
  │  标题填镜像名  ──▶  校验名称，检查上游是否存在              │
  │                    skopeo copy（全部架构，保留摘要）  ──▶  swr.cn-east-3.myhuaweicloud.com/sreyun/<原镜像名>
  │  ◀── 自动回复拉取命令、架构、大小、摘要 ── 设为公开 ─────────┘
  ▼
  docker pull swr.cn-east-3.myhuaweicloud.com/sreyun/<原镜像名>   # 国内直连，免登录
```

- **地址规则固定**：`swr.cn-east-3.myhuaweicloud.com/sreyun/` + 带域名的原镜像名。
- **与源镜像摘要一致**（`--preserve-digests`），可放心用 `@sha256:` 固定版本。
- **默认同步全部架构**（amd64 / arm64 …），目标已存在相同摘要时自动跳过。
- **名字写错时提前拦下**：同步前先确认上游存在，不存在时给出"你要的是不是"的建议。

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

装了[命令行工具](#-命令行工具-swr-mirror)的话，一条命令完成拉取和改名：`swr-mirror image vllm/vllm-openai:latest`。

> 🔎 **是否已同步？** 打开 [已同步清单 IMAGES.md](IMAGES.md)（镜像、Ollama / HuggingFace 模型、文件），按 `Ctrl + F` 搜索，或者运行 `swr-mirror search <关键字>`。清单从 SWR 自动生成，每次同步后刷新；机器可读版是 [images.json](images.json)。没有就按[下一节](#-请求同步新镜像)提交。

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

安装脚本优先从国内镜像仓库下载，并校验 sha256。也可以在 [Releases](https://github.com/sreyun/docker-registry-mirrors/releases) 下载安装包：Windows 的 `.msi`（安装到 Program Files 并加入系统 PATH）或 `.zip`，Linux 的 `.deb` / `.rpm` / `.apk`，以及各平台的 `.tar.gz`。私有化部署时可以直接从同步服务下载（见[客户端](#客户端)）。

**用法**

| 命令 | 作用 |
|------|------|
| `swr-mirror image nginx:1.27` | 拉取已同步的镜像并改回原名（自动选择 docker / podman / nerdctl） |
| `swr-mirror ollama qwen3:0.6b` | 下载 Ollama 模型到本机模型目录，之后直接 `ollama run`；没同步时改从 Ollama 官方仓库下载 |
| `swr-mirror hf Qwen/Qwen3-0.6B` | 下载 HuggingFace 模型目录，之后直接 `vllm serve`；依次尝试镜像仓库 → ModelScope → hf-mirror.com |
| `swr-mirror file <GitHub Release 地址>` | 下载 Release 文件；没同步时直接从 GitHub 下载 |
| `swr-mirror search vllm` | 搜索已同步的镜像、模型与文件 |
| `swr-mirror check <名称或地址>...` | 检查上游是否存在；写错时给出纠正建议（漏写用户名、近似标签、近似版本或文件名） |
| `swr-mirror request <名称或地址>...` | 提交同步请求：默认先检查上游，再在浏览器中打开填好标题的 Issue；设置了 `SWR_MIRROR_SERVER` 时直接提交到私有化同步服务，`--wait` 等待完成 |
| `swr-mirror serve` | 运行私有化同步服务（通常用 docker compose 部署） |

- **多源回退**：已同步的内容优先从镜像仓库下载，并逐个校验 sha256；没同步的自动换下一个来源，不用等同步。`--source` 可以指定只用某个来源，例如 `--source modelscope`。
- **下载更稳更快**：大文件分段并行下载（`-c` 设置连接数，默认 4），`hf` 还会同时下载多个文件（`-j`，默认 3）。中断后重新运行会断点续传；只对网络中断、超时、429、5xx 这类临时错误按指数退避重试。
- 认证走标准 Registry 流程，不绑定华为云；各节里的 `curl ... | bash` 下载脚本同样适用于任意仓库，适合不想安装程序的场景。

**环境变量**

| 变量 | 说明 |
|------|------|
| `SWR_MIRROR` | 镜像仓库，等同 `--mirror`：`<域名>/<命名空间>`，内网 HTTP 仓库写成 `http://<地址>/<命名空间>`；默认公共服务 |
| `SWR_MIRROR_SERVER` | 私有化同步服务地址，如 `http://192.168.1.10:8080`；设置后镜像仓库地址自动从服务获取 |
| `SWR_MIRROR_TOKEN` | 向私有化同步服务提交同步请求用的管理令牌 |
| `SWR_MIRROR_LAYOUT` | 镜像仓库的路径布局，`flat` 表示仓库名压平成一级（阿里云 / 腾讯云个人版）；私有化部署时自动获取 |
| `SWR_MIRROR_USERNAME` / `SWR_MIRROR_PASSWORD` | 需要登录才能拉取的仓库（如 Harbor 私有项目） |
| `HF_ENDPOINT` / `HF_TOKEN` | HuggingFace 地址（默认 `https://hf-mirror.com`，也可用 `--hf-endpoint`）与受限模型令牌 |

---

## 📥 请求同步新镜像

### 方式一：提交 Issue（推荐）

1. 打开 [Sync Image 模板](https://github.com/sreyun/docker-registry-mirrors/issues/new?template=sync-image.yml)，或者运行 `swr-mirror request <镜像名>` 自动打开并填好标题
2. **标题**填镜像名，多个用逗号或空格分隔（一次最多 20 个），例如：
   ```
   docker.io/vllm/vllm-openai:latest, ghcr.io/owner/app:v1
   ```
3. 提交后 Actions 自动同步，完成后在 Issue 下回复拉取命令并关闭 Issue。

**镜像名规则**

- 省略域名默认 `docker.io`，省略标签默认 `latest`；官方镜像可只写 `nginx:1.27`。
- Docker Hub **非官方镜像必须写「用户名/镜像名」**：✅ `docker.io/vllm/vllm-openai:qwen4` ❌ `docker.io/vllm-openai:qwen4`。
- 支持 `@sha256:` 摘要；私有镜像（需要登录才能拉取）无法同步。

**提交前自动检查**：同步开始前会先确认上游确实存在。名字写错（比如 Docker Hub 非官方镜像漏写用户名、标签不存在）时，机器人会跳过该项，并在 Issue 里给出建议，例如：

```
- docker.io/library/vllm-openai:qwen4：Docker Hub 上没有官方镜像 vllm-openai；非官方镜像要写成「用户名/镜像名」
  你要的是不是：
  - docker.io/vllm/vllm-openai:qwen4
```

本地也可以先用 `swr-mirror check <名称>` 检查。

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
swr-mirror ollama qwen3:0.6b
# 或者不安装程序，用脚本：
curl -fsSL https://cdn.jsdelivr.net/gh/sreyun/docker-registry-mirrors@main/tools/ollama-pull.sh | bash -s -- qwen3:0.6b

ollama run qwen3:0.6b
```

- 模型文件逐个校验 sha256 后放进本机 Ollama 模型目录（`$OLLAMA_MODELS` 或 `~/.ollama/models`），模型名、摘要都和官方一致。
- Ollama 以 Linux 服务运行时，模型目录在 `/usr/share/ollama/.ollama/models` 且归 `ollama` 用户所有，请用 `sudo -u ollama` 执行（脚本写成 `sudo -u ollama bash -s -- qwen3:0.6b`）。
- 为什么不能直接 `ollama pull swr...`：Ollama 客户端换取 token 时会带上自己的签名，SWR 不认，会返回 401。

---

## 🤗 HuggingFace 模型（vLLM）

用 [Sync Model 模板](https://github.com/sreyun/docker-registry-mirrors/issues/new?template=sync-model.yml) 同步，标题写模型名（也可以直接粘贴模型页网址）：

```
huggingface.co/Qwen/Qwen3-0.6B
```

同步完成后下载并用 vLLM 启动：

```bash
# 下载到 ./Qwen3-0.6B（断点续传，逐个校验 sha256）
swr-mirror hf Qwen/Qwen3-0.6B
# 或者不安装程序，用脚本（需要 curl 与 python3）：
curl -fsSL https://cdn.jsdelivr.net/gh/sreyun/docker-registry-mirrors@main/tools/hf-pull.sh | bash -s -- Qwen/Qwen3-0.6B

# 本机 vLLM
vllm serve ./Qwen3-0.6B --served-model-name Qwen/Qwen3-0.6B

# 或者用同步好的 vLLM 镜像（先用 Sync Image 同步需要的 vllm/vllm-openai 标签）
docker run --gpus all -p 8000:8000 -v "$PWD/Qwen3-0.6B:/models/Qwen3-0.6B" \
  swr.cn-east-3.myhuaweicloud.com/sreyun/docker.io/vllm/vllm-openai:latest \
  --model /models/Qwen3-0.6B --served-model-name Qwen/Qwen3-0.6B
```

- 每个文件作为一层存进 `swr.cn-east-3.myhuaweicloud.com/sreyun/models/huggingface.co/<组织>/<模型>`（小写），标签是分支名和完整提交 sha；固定版本时写 `Qwen/Qwen3-0.6B@<提交 sha>`。
- 清单符合 [CNCF ModelPack](https://github.com/modelpack/model-spec) 规范：每层按用途标记为权重、权重配置、文档或代码，config 记录来源、提交与许可证。因此也可以直接用 ModelPack 生态的工具，例如只下载部分文件：

  ```bash
  modctl fetch swr.cn-east-3.myhuaweicloud.com/sreyun/models/huggingface.co/qwen/qwen3-0.6b:main \
    --output ./Qwen3-0.6B --patterns '*.json'
  ```

  v1.1 及以前同步的模型，再次同步时会复用已有文件，自动升级为 ModelPack 格式。
- 同步时逐个文件流式上传，大文件按 HuggingFace 提供的 sha256 断点续传：中断后评论 `/retry`，已上传的文件会跳过。
- 单个模型默认不超过 40 GB（仓库变量 `HF_MAX_GB` 可调），一次最多 3 个；受限（gated）和私有模型在公共服务上无法同步（私有化部署可以配置 `HF_TOKEN`）。
- 下载下来的就是普通模型目录，Transformers、SGLang、llama.cpp 转换脚本等同样可用。
- 也可以用国内现成的源：vLLM 设置 `VLLM_USE_MODELSCOPE=True` 从 [ModelScope](https://modelscope.cn/) 下载，或设置 `HF_ENDPOINT=https://hf-mirror.com`。

---

## 📦 GitHub Release 文件

国内下载 `github.com/.../releases/download/...` 很慢，可以用 [Sync File 模板](https://github.com/sreyun/docker-registry-mirrors/issues/new?template=sync-file.yml) 同步，标题写下载地址（一次最多 10 个，单个不超过 2 GiB）：

```
https://github.com/derailed/k9s/releases/download/v0.32.5/k9s_Linux_amd64.tar.gz
```

同步完成后，把原来的下载地址交给命令行工具或脚本即可：

```bash
swr-mirror file https://github.com/derailed/k9s/releases/download/v0.32.5/k9s_Linux_amd64.tar.gz
# 或者：
curl -fsSL https://cdn.jsdelivr.net/gh/sreyun/docker-registry-mirrors@main/tools/file-pull.sh | \
  bash -s -- https://github.com/derailed/k9s/releases/download/v0.32.5/k9s_Linux_amd64.tar.gz
```

- 文件以 OCI 制品存放在 `swr.cn-east-3.myhuaweicloud.com/sreyun/files/github.com/<用户>/<仓库>:<标签>__<文件名>`，下载时校验 sha256。
- 不想用脚本也可以：机器人回复里附有纯 `curl` 命令，或者用 `oras pull`。
- 维护者手动批量同步：`gh workflow run file-sync.yml -R sreyun/docker-registry-mirrors -f urls='<地址1> <地址2>'`（一次最多 100 个，已同步过的地址直接复用）。
- **程序集成**：地址规则固定且可离线计算（见 `tools/file-pull.sh`），清单 `layers` 中唯一的 `application/octet-stream` 层摘要即文件 sha256，可直接用于校验。文件层下载会 302 到有效期约 1 分钟的对象存储预签名地址，请在下载前再换取，不要缓存跳转地址。部署平台可据此在外部下载源之前优先使用这里同步的文件，未同步时再回退原地址。
- pip / npm / apt / Maven 等包请直接用国内现成的源，例如 [清华 TUNA](https://mirrors.tuna.tsinghua.edu.cn/)、[阿里云](https://developer.aliyun.com/mirror/)、[中科大](https://mirrors.ustc.edu.cn/)。

---

## 🚢 在 Kubernetes / docker-compose 中引用镜像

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

## 🎯 目标仓库：华为云 / 阿里云 / 腾讯云 / Harbor

同步的内容可以推送到任意 OCI 镜像仓库，并且可以**同时配置多个**：第一个启用的是**主仓库**（从海外拉取后推送到这里，客户端也从这里拉取），其余仓库从主仓库原样复制（`oras copy`），海外流量只走一次，摘要保持不变。某个仓库复制失败只会在结果里给出警告，不影响其他仓库。同一个仓库地址只能使用一个账号（多个命名空间可以配置成多个目标，但账号要相同）。

| 类型 | 地址示例 | 登录 | 默认布局 | 公开与否 |
|------|----------|------|----------|----------|
| `huawei` 华为云 SWR | `swr.cn-east-3.myhuaweicloud.com` | 只填 AK/SK 即可（自动计算长期登录密码），也可以填用户名密码 | nested | 同步后自动设为公开（需要 AK/SK） |
| `aliyun` 阿里云 ACR | 个人版 `registry.cn-hangzhou.aliyuncs.com`，企业版 `<实例>-registry.cn-hangzhou.cr.aliyuncs.com` | 阿里云账号全名 + ACR 固定密码 | flat | 由命名空间的「默认仓库类型」决定；需开启「自动创建仓库」 |
| `tencent` 腾讯云 TCR | 个人版 `ccr.ccs.tencentyun.com`，企业版 `<实例>.tencentcloudcr.com` | 腾讯云账号 ID + 镜像仓库密码 | flat | 由命名空间设置决定；命名空间需先创建 |
| `harbor` Harbor | `harbor.example.com` | Harbor 用户或 robot 账号 | nested | 项目不存在时自动创建（可设为公开项目；robot 账号需先手动建项目） |
| `generic` 通用仓库 | `registry:5000`、`192.168.1.10:5000` | 可选 | nested | 由仓库自身控制 |

**路径布局**：同步内容按「带域名的原始路径」存放，例如 `docker.io/library/nginx`。阿里云、腾讯云的**个人版不支持多级仓库名**，需要用 `flat` 布局把路径压平成一级：

| 原始路径 | nested | flat |
|----------|--------|------|
| `docker.io/library/nginx:1.27` | `<命名空间>/docker.io/library/nginx:1.27` | `<命名空间>/docker.io_library_nginx:1.27` |
| HuggingFace `Qwen/Qwen3-0.6B` | `<命名空间>/models/huggingface.co/qwen/qwen3-0.6b` | `<命名空间>/models_huggingface.co_qwen_qwen3-0.6b` |

为了保证不同路径不会得到同一个名字，原路径含 `_`、压平后恰好以「-16 位十六进制」结尾或超过 64 个字符时，名字末尾会加上路径的哈希（如 `quay.io_foo_bar_x-cfd285bf5592f59c`），其余路径只做替换。主仓库是 flat 布局时，客户端需要知道这一点：私有化部署时 `swr-mirror` 自动获取，其他情况加 `--layout flat`（或环境变量 `SWR_MIRROR_LAYOUT=flat`），下载脚本加 `LAYOUT=flat`。同步结果里给出的命令已经包含这些设置。

**私有化部署**：在网页「目标仓库」页面添加、编辑、调整顺序和测试连接（检查能否访问、登录、推送权限，以及 Harbor 项目是否存在）。密码保存在数据卷的 `/data/targets.json`（只有服务用户可读），页面上不回显。

**GitHub 版**：把 JSON 保存为仓库密钥 `SYNC_TARGETS`（`setup-fork.sh --add-targets` 可以交互生成）：

```json
[
  {"type": "huawei",  "registry": "swr.cn-east-3.myhuaweicloud.com", "namespace": "myorg",
   "ak": "<AK>", "sk": "<SK>", "public": true},
  {"type": "aliyun",  "registry": "registry.cn-hangzhou.aliyuncs.com", "namespace": "myorg",
   "username": "<阿里云账号>", "password": "<ACR 固定密码>", "name": "阿里云杭州"},
  {"type": "tencent", "registry": "ccr.ccs.tencentyun.com", "namespace": "myorg",
   "username": "<账号 ID>", "password": "<密码>"},
  {"type": "harbor",  "registry": "harbor.example.com", "namespace": "mirror",
   "username": "admin", "password": "<密码>", "public": true}
]
```

每项可用的字段：`type`、`name`、`registry`、`namespace`、`username` / `password`、`ak` / `sk`（华为云）、`layout`（`nested` / `flat`，省略时按类型取默认值）、`public`、`plain_http`、`insecure`（自签名证书）、`public_registry`（客户端地址，如 `https://hub.example.com`）、`disabled`。已同步清单与存储报告仍然读取仓库变量 `REGISTRY` / `NAMESPACE` 指向的华为云 SWR。

---

## 🍴 Fork 部署你自己的同步服务

想同步到自己的云账号（自定义命名空间、团队私有使用、或同步进内网仓库）：

1. Fork 本仓库，在华为云 [SWR 控制台](https://console.huaweicloud.com/swr/) 创建组织（即命名空间）。
2. 在 Fork 出来的仓库目录里运行一键初始化（需要已登录的 [GitHub CLI](https://cli.github.com/)）：

   ```bash
   bash tools/setup-fork.sh --registry swr.cn-east-3.myhuaweicloud.com --namespace <你的组织名>
   ```

   它会开启 Issues 与 Actions（Fork 默认关闭）、创建 9 个同步标签、设置仓库变量，并提示录入缺少的密钥（输入不回显）。
3. 用 Sync Image 模板提一个 Issue 测试，例如标题 `docker.io/library/busybox:1.37`。
4. 客户端指向你的仓库：`export SWR_MIRROR=swr.cn-east-3.myhuaweicloud.com/<你的组织名>`（下载脚本用 `MIRROR=...`）。

**配置项**（脚本会自动设置，也可以在 **Settings → Secrets and variables → Actions** 手动维护）：

| 名称 | 类型 | 说明 |
|------|------|------|
| `HW_ACCESS_KEY` / `HW_SECRET_KEY` | Secret | 华为云 AK / SK，建议使用只授予 SWR 权限的 IAM 子用户；只交给本仓库源码编译的 swr-mirror 使用 |
| `REGISTRY` | Variable | SWR 地址，如 `swr.cn-east-3.myhuaweicloud.com` |
| `NAMESPACE` | Variable | SWR 组织名 |
| `ALLOW_PUBLIC_SYNC` | Variable（可选） | `true` 时允许任何人通过 Issue 触发同步（默认只允许仓库成员） |
| `HF_MAX_GB` | Variable（可选） | 单个 HuggingFace 模型的大小上限，默认 40 |
| `SYNC_TARGETS` | Secret（可选） | 多个目标仓库（JSON），设置后取代 `REGISTRY` / `NAMESPACE` 作为同步目标，见[目标仓库](#-目标仓库华为云--阿里云--腾讯云--harbor) |
| `EXTRA_REGISTRY` / `EXTRA_NAMESPACE` / `EXTRA_LAYOUT` | Variable（可选） | 旧方式：一个额外同步目标（仍然兼容，建议改用 `SYNC_TARGETS`） |
| `EXTRA_USERNAME` / `EXTRA_PASSWORD` | Secret（可选） | 旧方式：额外同步目标的登录凭据 |

> 从旧版本升级的 Fork：`REGISTRY`、`NAMESPACE` 已从 Secret 改为 Variable（它们不是敏感信息，存为 Secret 会导致日志里仓库名被打码），请重新运行 `setup-fork.sh` 或手动添加这两个变量。

### 同时同步到阿里云、腾讯云、Harbor

在初始化时加上 `--add-targets`，按提示录入各个目标仓库（密码输入不回显、不落盘），脚本会把它们保存为 `SYNC_TARGETS` 密钥：

```bash
bash tools/setup-fork.sh --registry swr.cn-east-3.myhuaweicloud.com --namespace myorg --add-targets
```

也可以写好 JSON 文件后用 `--targets targets.json` 导入。格式与各类仓库的说明见[目标仓库](#-目标仓库华为云--阿里云--腾讯云--harbor)。

### 批量同步与存储报告

- **Batch Image Sync**（`batch-sync.yml`）：按 `.github/sync-lists/` 下的列表文件批量同步，可以指定目标仓库、命名空间以及是否去掉源域名。默认同步 KubeSphere v4.1.3 全套镜像到 `swr.cn-east-2.myhuaweicloud.com/ks/`。
- **SWR Storage Report**（`swr-cleanup.yml`）：每月生成同步内容的存储占用报告，列出长期未更新的标签。手动运行并勾选 `apply` 才会删除；只处理同步来的仓库，命名空间里你自己推送的镜像不会被列出或删除。

---

## 🏢 私有化部署（docker compose）

不想依赖 GitHub，或者要在公司内网使用时，可以把整套同步服务部署在自己的服务器上：用网页或命令行提交同步，服务器（必要时通过代理）从海外拉取，推送到自带的镜像仓库或你已有的 Harbor / 华为云 SWR / 阿里云 ACR，局域网内的机器从这里拉取。

```
  浏览器 / swr-mirror request ──▶ 同步服务 :8080 ──（代理）──▶ Docker Hub、ghcr.io、Ollama、HuggingFace、GitHub
                                       │ skopeo / oras
                                       ▼
  docker pull / swr-mirror ◀──── 镜像仓库 :5000（自带 registry:2，或 Harbor、SWR、ACR 等）
```

### 部署

服务器需要 Docker 与 Docker Compose v2.23 及以上。所需镜像（同步服务 amd64 / arm64、registry:2）都已同步到华为云 SWR，国内可以直接拉取。

```bash
mkdir swr-mirror && cd swr-mirror
base=https://cdn.jsdelivr.net/gh/sreyun/docker-registry-mirrors@main/deploy
curl -fsSL -o docker-compose.yml $base/docker-compose.yml
curl -fsSL -o .env $base/.env.example
vi .env                        # 按需修改：代理、目标仓库、管理令牌等
docker compose up -d
docker compose exec server cat /data/admin-token   # 没有设置 ADMIN_TOKEN 时自动生成的管理令牌
```

### 网页

浏览器打开 `http://<服务器>:8080`，点右上角「登录」填入令牌：管理令牌可以使用全部功能，提交令牌可以提交、重试、取消同步，不登录只能查看（开启 `READ_AUTH` 时查看也需要登录）。

| 页面 | 用途 |
|------|------|
| 工作台 | 进行中 / 待审批 / 近 7 天成功率 / 订阅 / 存储概览；需要处理的事项（待审批可直接批准、失败的任务、出错的订阅、磁盘不足）；快速同步；首次使用的三步引导 |
| 新建同步 | 混合填写镜像、Ollama 模型、HuggingFace 模型与 GitHub Release 地址，按类别分别建任务；或者拖入 Kubernetes 清单、Helm Chart、compose 文件、Dockerfile 批量导入其中的镜像 |
| 任务 | 按状态、类型筛选与搜索；详情页有实时日志、每一项的摘要与大小、漏洞扫描结果与 SBOM 下载，可以取消、重新同步、审批 |
| 已同步内容 | 按类型筛选与搜索，一键复制获取命令；存储用量；管理员可以删除不需要的标签 |
| 订阅 | 跟踪上游新版本、定时重新同步会变化的标签 |
| 目标仓库 · 同步策略 · 安全扫描 · 通知与监控 | 管理员配置（只对管理员显示） |
| 客户端 | 命令行工具的下载地址与配置方法 |

### 客户端

```bash
export SWR_MIRROR_SERVER=http://<服务器>:8080
export SWR_MIRROR_TOKEN=<提交令牌>          # 只有提交同步请求需要；配置了 SUBMIT_TOKEN 时用它，不必把管理令牌发给用户

swr-mirror request --wait vllm/vllm-openai:latest   # 提交到私有服务并等待完成
swr-mirror image vllm/vllm-openai:latest            # 镜像仓库地址自动从服务获取
swr-mirror hf Qwen/Qwen3-0.6B
swr-mirror search vllm
```

- 内网机器访问不了 GitHub 时，可以直接从同步服务下载命令行工具：`curl -fL -o /usr/local/bin/swr-mirror http://<服务器>:8080/dl/swr-mirror-linux-amd64 && chmod +x /usr/local/bin/swr-mirror`（网页「客户端」页列出了全部平台）。
- `hf-pull.sh` 等下载脚本也由服务提供：`curl -fsSL http://<服务器>:8080/tools/hf-pull.sh | MIRROR=http://<服务器>:5000/mirror bash -s -- Qwen/Qwen3-0.6B`。

### 从 HTTP 仓库拉取

自带仓库默认使用 HTTP。Docker 只允许 `localhost` 走 HTTP，其他机器需要配置后才能拉取：

Docker：在 `/etc/docker/daemon.json` 中加入下面的内容，然后 `systemctl restart docker`：

```json
{ "insecure-registries": ["192.168.1.10:5000"] }
```

containerd：

```toml
# containerd 1.5+（Kubernetes 节点）：/etc/containerd/certs.d/192.168.1.10:5000/hosts.toml
# 需要 containerd 配置中 registry.config_path 指向 /etc/containerd/certs.d
server = "http://192.168.1.10:5000"

[host."http://192.168.1.10:5000"]
  capabilities = ["pull", "resolve"]
```

`swr-mirror` 与各下载脚本不受影响，直接支持 HTTP 仓库。

### 正式使用：加一层 HTTPS

在前面放 Nginx、Caddy 等反向代理，例如把 `hub.example.com` 转发到 5000 端口、`mirror.example.com` 转发到 8080 端口，然后在 `.env` 中设置：

```bash
PUBLIC_REGISTRY=https://hub.example.com     # 客户端用 HTTPS 拉取；同步服务推送仍走内部 HTTP
PUBLIC_URL=https://mirror.example.com
```

之后客户端不再需要 `insecure-registries` 配置，结果页与 `swr-mirror` 都会使用 HTTPS 地址。推送大镜像时，反向代理要放开请求体大小限制（如 Nginx 的 `client_max_body_size 0;`）。

### 配置

全部配置在 `.env` 中（[.env.example](deploy/.env.example) 里有完整说明），修改后重新 `docker compose up -d` 生效。常用项：

| 变量 | 说明 |
|------|------|
| `ADMIN_TOKEN` | 管理令牌：所有操作，包括管理目标仓库；留空自动生成，保存在数据卷的 `/data/admin-token` |
| `SUBMIT_TOKEN` | 提交令牌（可选）：只能提交、重试、取消同步，发给命令行用户；留空时提交同步也需要管理令牌 |
| `READ_AUTH` | `true` 时查看任务和已同步内容也需要令牌（默认局域网内可直接查看） |
| `HTTP_PROXY` / `HTTPS_PROXY` / `NO_PROXY` | 访问上游用的代理；目标仓库与本机自动排除 |
| `DOCKERHUB_MIRROR` | 没有代理时使用的 Docker Hub 镜像源 |
| `HF_ENDPOINT` / `HF_TOKEN` | HuggingFace 地址（如 `https://hf-mirror.com`）与受限模型令牌 |
| `GITHUB_PROXY` | GitHub 下载加速前缀 |
| `REGISTRY` / `NAMESPACE` / `REGISTRY_*` / `HW_AK` / `EXTRA_*` | 初始目标仓库：只在首次启动时导入，之后在网页「目标仓库」页面管理 |
| `PUBLIC_URL` | 本服务的对外地址；留空时按访问地址推算 |
| `WORKERS` / `JOB_TIMEOUT_HOURS` | 并发任务数（默认 2）、单个任务最长时间（默认 6 小时） |
| `TRIVY_DB_REPOSITORY` / `TRIVY_SKIP_DB_UPDATE` 等 | 漏洞库地址、离线使用；扫描本身在网页「安全扫描」页面开启 |
| `SERVER_PORT` / `REGISTRY_PORT` | 对外端口，默认 8080 / 5000 |

**目标仓库**：在网页「目标仓库」页面添加华为云、阿里云、腾讯云、Harbor 等仓库，调整顺序决定哪个是主仓库，见[目标仓库](#-目标仓库华为云--阿里云--腾讯云--harbor)。完全不需要自带仓库时，清空 `.env` 中的 `COMPOSE_PROFILES`，并在网页上删除「自带仓库」这个目标。

### 同步策略与审批

在「同步策略」页面配置，对网页、命令行、API 提交的同步都生效：

- **允许 / 禁止规则**：匹配规范化后的名字（如 `docker.io/library/nginx:1.27`、`huggingface.co/Qwen/Qwen3-0.6B`）。`*` 匹配一级路径内的字符，`**` 匹配任意字符；不带通配符时按前缀匹配到路径边界，`docker.io/library` 即全部官方镜像。禁止优先于允许。
- **不匹配任何规则时**：直接同步、需要审批或禁止。需要审批的同步会建成「待审批」任务，管理员在工作台或任务详情中批准后才开始；也可以设置「用提交令牌提交的同步一律需要审批」。用管理令牌提交的同步不需要审批。
- **大小上限**：单个镜像（单个架构的压缩大小）、单个文件、单个模型，超过的在下载前就会被拒绝。
- 页面右侧的「试一试」可以在保存前预览一组名字会被怎么处理。

### 订阅：跟踪新版本与定时同步

在「订阅」页面添加，最短每小时检查一次，结果显示在列表里，有更新时也会发通知：

- **跟踪新版本**：例如镜像仓库 `nginx`、标签规则 `1.27.*`、排除 `*-alpine*`、同步最新的 2 个。每次检查读取上游全部标签，按版本号排序，目标仓库没有的、或与上游摘要不同的才同步。保存前可以「预览」会同步哪些标签。
- **清理旧标签**（可选）：同时删除目标仓库中符合规则、但不在最新几个之内的标签，作为保留策略。与保留的标签是同一个镜像时跳过；上游没有任何匹配的标签时（多半是规则写错）不清理。
- **定时同步固定条目**：例如 `nginx:latest`、`huggingface.co/Qwen/Qwen3-0.6B`。镜像每次比较上游与目标仓库的摘要，变化时才同步。

### 安全扫描与签名

在「安全扫描」页面开启（同步服务镜像自带 Trivy）：

- **漏洞扫描**：每次同步完成后按摘要扫描主仓库中的镜像，结果按严重 / 高危 / 中危 / 低危统计，显示在任务详情与「安全扫描」页面；达到设置级别的会发「发现漏洞」通知。扫描在同步之后进行，不会阻止同步。
- **SBOM**：同时生成 CycloneDX 格式的 SBOM，与完整的漏洞报告一起在任务详情中下载。
- **复制签名**：同步镜像时一并复制 cosign 的签名、证明与 SBOM（`sha256-<摘要>.sig/.att/.sbom` 标签），下游可以照常用 `cosign verify` 校验。本服务不校验签名。
- 漏洞库首次扫描时下载到数据卷，需要能访问 mirror.gcr.io；内网可以设置 `TRIVY_DB_REPOSITORY` 指向自己同步的副本，完全离线时设置 `TRIVY_SKIP_DB_UPDATE=true`。
- 每个任务的结果里都记录了每一项的摘要与大小（`GET /api/jobs/{id}` 的 `results`），便于审计。

### 批量导入

网页「新建同步」切换到「从清单导入」，拖入文件即可；命令行用 `-f`：

```bash
swr-mirror request --wait -f deploy.yaml -f docker-compose.yml
helm template my ./chart | swr-mirror request -f -       # Helm Chart 先渲染
swr-mirror request -f mychart-1.0.0.tgz                  # 或直接读取 Chart 包里的 values.yaml
```

能识别 Kubernetes 清单与 `helm template` 输出中的 `image:`、Helm values 中的 `image: {registry, repository, tag}`、docker-compose 的 `image:`（`${TAG:-默认值}` 取默认值）、Dockerfile 的 `FROM`、JSON 中的 `"image"`。含模板语法或没有默认值的变量的引用无法确定，会单独列出来。只做文本识别，不执行文件中的任何内容。

### 通知与监控

- **通知**：在「通知与监控」页面添加企业微信、钉钉、飞书群机器人（支持加签）或通用 Webhook（JSON，可选 HMAC 签名 `X-Swr-Mirror-Signature`），按事件订阅：同步失败、同步成功、等待审批、发现漏洞、订阅有更新或出错。Webhook 地址与密钥不回显。
- **Prometheus**：`GET /metrics`，主要指标有 `swr_mirror_jobs`（按状态）、`swr_mirror_jobs_finished_total`、`swr_mirror_items_total`、`swr_mirror_synced_bytes_total`、`swr_mirror_job_duration_seconds`、`swr_mirror_vulnerabilities_found_total`、`swr_mirror_subscription_runs_total`、`swr_mirror_notify_failures_total`。开启 `READ_AUTH` 时抓取需要带令牌。

### 升级、备份与清理

```bash
docker compose pull && docker compose up -d     # 升级到最新版本（运行中的任务会在重启后续跑）
```

- 数据在两个卷中：`swr-mirror_server-data`（任务记录、日志、目标仓库与设置、管理令牌、漏洞库）与 `swr-mirror_registry-data`（自带仓库的全部内容），备份这两个卷即可。
- 删除不需要的内容：管理员在「已同步内容」中选择标签删除（从全部启用的目标仓库删除；华为云 SWR 通过管理接口按标签删除），或者用订阅的「清理旧标签」自动删除。自带仓库删除后需要执行垃圾回收才会释放磁盘空间（回收期间先停止同步服务，避免和推送冲突）：

  ```bash
  docker compose stop server
  docker compose exec registry registry garbage-collect --delete-untagged /etc/docker/registry/config.yml
  docker compose start server
  ```

### HTTP API

网页与命令行工具使用的都是下面这组接口，也可以接入自己的平台。提交、重试、取消同步需要 `Authorization: Bearer <提交令牌或管理令牌>`，目标仓库相关的接口只接受管理令牌。

| 方法与路径 | 说明 |
|------|------|
| `GET /api/config` | 客户端拉取用的仓库地址、版本、当前令牌的身份（`role`） |
| `POST /api/jobs` | 提交同步，`{"input": "nginx:1.27\nhuggingface.co/Qwen/Qwen3-0.6B", "multi_arch": true}`；按类别拆成多个任务返回 |
| `GET /api/jobs`、`GET /api/jobs/{id}` | 任务列表；任务详情（含 Markdown 格式的结果） |
| `GET /api/jobs/{id}/log?offset=N` | 增量读取运行日志 |
| `POST /api/jobs/{id}/retry`、`POST /api/jobs/{id}/cancel` | 重新同步、取消 |
| `POST /api/jobs/{id}/approve`、`POST /api/jobs/{id}/reject` | 审批待审批的任务（管理令牌） |
| `GET /api/jobs/{id}/files/{name}` | 下载漏洞报告（`scan-N.json`）与 SBOM（`sbom-N.cdx.json`） |
| `POST /api/extract?name=<文件名>` | 从清单 / Chart / compose / Dockerfile 中提取镜像（请求体为文件内容，不创建任务） |
| `GET /api/subscriptions`、`POST`、`PUT` / `DELETE /api/subscriptions/{id}` | 订阅的增删改查（修改需要管理令牌）；`POST /api/subscriptions/{id}/run` 立即检查，`POST /api/subscriptions/preview` 预览 |
| `GET` / `PUT /api/settings` | 同步策略、安全扫描、通知设置（管理令牌）；`POST /api/settings/policy/check` 预览策略，`POST /api/settings/notify/test` 发送测试通知 |
| `POST /api/catalog/delete` | 从全部目标仓库删除已同步内容的标签（管理令牌） |
| `GET /api/storage` | 存储用量 |
| `GET /metrics` | Prometheus 指标 |
| `GET /api/index.json` | 已同步内容清单（与 `images.json` 格式相同） |
| `GET /api/targets`、`POST /api/targets`、`PUT` / `DELETE /api/targets/{id}` | 目标仓库的增删改查（只接受管理令牌；密码不回显，地址与类型不变时留空表示沿用） |
| `POST /api/targets/{id}/test`、`POST /api/targets/order` | 测试连接；调整顺序（`{"ids": [...]}`，第一个是主仓库） |
| `GET /healthz` | 健康检查 |

```bash
curl -H "Authorization: Bearer $TOKEN" -d '{"input":"nginx:1.27"}' http://<服务器>:8080/api/jobs
```

### 安全设计

- 自带仓库拆成两个容器共用一份存储：可写的只在 compose 内部网络可见，对外的 5000 端口只读，局域网内的机器无法往仓库里推送。
- 两级令牌：管理令牌可以管理目标仓库、设置、订阅并审批，提交令牌只能提交同步；同步策略可以要求提交令牌的同步经过审批。同步脚本拿不到任何令牌；仓库密码不经命令行或环境变量传递，只保存在只有服务用户可读（0600）的配置与凭据文件中，接口不回显。
- 修改目标仓库的地址或类型时必须重新填写密码，已保存的密码不会被发往新的地址（包括「测试连接」）。
- 每个任务使用单独的临时目录，任务结束（包括取消、超时）后删除，服务启动时也会清理残留文件。
- 输入校验与 GitHub 版相同：只经环境变量传给脚本、严格的正则校验，不会拼进命令。
- 服务以非 root 用户运行；大文件下载到数据卷，不占用容器层。

**自行构建镜像**：在仓库根目录 `docker build -t swr-mirror-server .`，然后把 `.env` 里的 `SERVER_IMAGE` 改成 `swr-mirror-server`。

---

## 🔧 自建实时镜像代理

如果需要像 `registry-mirrors` 那样**透明加速、无需逐个同步**，可以用一台海外服务器 + 域名，基于 [crproxy](https://github.com/DaoCloud/crproxy) 自建代理，详见 [dockerproxy/README.md](dockerproxy/README.md)。

---

## ❓ 常见问题

<details>
<summary><b>Q1：以前的 <code>kubesre.xyz</code> 加速地址还能用吗？</b></summary>

不能。该域名已失效，现在解析到域名停放页面。**请立刻从 `/etc/docker/daemon.json` 的 `registry-mirrors` 中删除**，否则不仅拉取失败，域名一旦被他人注册还可能返回不可信的镜像。请改用本项目的同步地址，或自建代理。
</details>

<details>
<summary><b>Q2：同步失败怎么办？</b></summary>

机器人（私有化部署时是任务结果页）会说明原因，常见的有：
- **标签不存在**：到源仓库核对标签拼写。
- **找不到官方镜像**：Docker Hub 非官方镜像要写成「用户名/镜像名」。
- **私有镜像**：需要登录才能拉取的镜像无法同步。

修正 Issue 标题后评论 `/retry` 即可重试；私有化部署在任务页点「重新同步」。
</details>

<details>
<summary><b>Q3：公共服务稳定吗？可以用于生产吗？</b></summary>

公共服务的镜像存放在华为云 SWR，拉取速度和稳定性取决于 SWR 本身，一般足以支撑开发与测试。生产环境建议 [Fork 一份](#-fork-部署你自己的同步服务) 同步到自己的账号，或者[私有化部署](#-私有化部署docker-compose)，避免依赖公益服务。
</details>

<details>
<summary><b>Q4：镜像会随上游更新吗？</b></summary>

不会自动更新。`latest` 等可变标签只反映同步那一刻的内容；需要最新版本时重新提交同步即可（摘要相同时会自动跳过）。
</details>

<details>
<summary><b>Q5：拉取私有化部署的仓库时报 <code>server gave HTTP response to HTTPS client</code>？</b></summary>

自带仓库默认使用 HTTP，需要在客户端配置 `insecure-registries`（containerd 配置 `hosts.toml`），或者在前面加一层 HTTPS 反向代理，见[从 HTTP 仓库拉取](#从-http-仓库拉取)。
</details>

<details>
<summary><b>Q6：私有化部署的服务器访问不了海外网络怎么办？</b></summary>

在 `.env` 中配置 `HTTPS_PROXY` / `HTTP_PROXY`；没有代理时，可以分别设置 `DOCKERHUB_MIRROR`（Docker Hub 镜像源）、`HF_ENDPOINT=https://hf-mirror.com`、`GITHUB_PROXY`（GitHub 下载加速前缀）。ghcr.io、quay.io 等其他仓库仍需要代理。
</details>

<details>
<summary><b>Q7：其他可用的国内镜像方案？</b></summary>

- [DaoCloud public-image-mirror](https://github.com/DaoCloud/public-image-mirror)
- [自建实时代理](dockerproxy/README.md)
</details>

---

## 📂 项目结构

| 路径 | 作用 |
|------|------|
| `.github/workflows/target-image-sync.yml` | 镜像与 Ollama 模型同步（Issue / `/retry` 评论 / 手动触发） |
| `.github/workflows/file-sync.yml` | GitHub Release 文件同步 |
| `.github/workflows/hf-sync.yml` | HuggingFace 模型同步（CNCF ModelPack 格式） |
| `.github/workflows/batch-sync.yml`、`.github/sync-lists/` | 按列表文件批量同步（默认 KubeSphere v4.1.3） |
| `.github/workflows/update-index.yml` | 同步完成后生成 `IMAGES.md` 与 `images.json` |
| `.github/workflows/swr-cleanup.yml` | 存储占用报告与过期标签清理（默认只报告） |
| `.github/workflows/release.yml` | 推送 `v*` 标签时发布安装包与同步服务镜像，并同步到国内镜像仓库 |
| `.github/workflows/go-ci.yml` | Go 测试、交叉编译与联网冒烟测试 |
| `.github/workflows/server-ci.yml` | 私有化部署端到端测试（docker compose） |
| `.github/actions/swr-mirror/` | 从当前提交编译 swr-mirror，供各工作流使用 |
| `.github/scripts/sync-image.sh`、`sync-file.sh`、`sync-hf.sh` | 各类同步流程：校验、复制、设为公开、回复结果（GitHub 与私有化部署共用） |
| `.github/scripts/common.sh` | 共用函数：回复、权限、上游检查、多个目标仓库、两种运行环境的适配 |
| `.github/scripts/swr-login.sh` | 由 AK/SK 计算 SWR 长期登录凭据并登录 |
| `.github/scripts/build-index.py` | 生成已同步清单 |
| `.github/scripts/install-tools.sh` | 安装 skopeo 与 oras（校验 sha256） |
| `cmd/swr-mirror/` | 命令行工具，以及工作流使用的内部命令（`normalize`、`check`、`swr`、`modelpack`、`manifest-info`、`targets`） |
| `internal/server` | 私有化同步服务：任务队列、HTTP API、网页、同步策略与审批、订阅、漏洞扫描、通知与指标 |
| `internal/extract` | 从 Kubernetes 清单、Helm Chart、docker-compose、Dockerfile 中识别镜像（批量导入） |
| `internal/targets` | 目标仓库：华为云 / 阿里云 / 腾讯云 / Harbor / 通用仓库的配置、路径布局、登录、Harbor 项目、复制与测试连接 |
| `Dockerfile`、`deploy/` | 同步服务镜像与 docker compose 部署文件 |
| `internal/names` | 名称规范化：命令行工具与同步流程共用的唯一实现 |
| `internal/upstream` | 上游存在性检查与纠正建议 |
| `internal/huaweicloud` | SWR 管理接口（AK/SK 签名），取代华为云 CLI |
| `internal/modelpack` | CNCF ModelPack 清单生成 |
| `internal/registry`、`internal/download`、`internal/hfsource` | Registry 客户端、下载引擎、多源模型列表 |
| `.goreleaser.yaml`、`packaging/windows/` | 打包配置：zip / tar.gz / deb / rpm / apk 与 MSI |
| `tools/install.sh`、`tools/install.ps1` | 一行命令安装 swr-mirror |
| `tools/setup-fork.sh` | Fork 后一键初始化 |
| `tools/*-pull.sh` | 不安装程序时使用的下载脚本（支持任意仓库） |
| `dockerproxy/` | 自建实时镜像代理的部署文档 |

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

- 修改同步脚本时请保持「外部输入只经环境变量读取、严格正则校验」的安全约定（见 `sync-image.sh` 头部注释），并确保 GitHub 与私有化部署两种运行环境都能工作。
- Go 代码只用标准库；提交前运行 `gofmt`、`go vet ./...` 与 `go test ./...`。CI 会额外用 docker compose 跑一遍私有化部署的端到端测试。

---

## ❤️ 支持这个项目

- ⭐ **Star 本项目**：你的 Star 是最大的鼓励！
- 💖 **[GitHub Sponsors](https://github.com/sponsors/sreyun)**：赞助服务器与存储费用，支持持续维护。
- 📧 **商业合作**：企业定制需求请联系 bigdatasafe@gmail.com

---

## 📄 许可证与致谢

本项目采用 [MIT License](LICENSE)，源自 [kubesre/docker-registry-mirrors](https://github.com/kubesre/docker-registry-mirrors)。感谢 [skopeo](https://github.com/containers/skopeo)、[oras](https://github.com/oras-project/oras)、[CNCF ModelPack](https://github.com/modelpack/model-spec)、[Distribution（registry:2）](https://github.com/distribution/distribution)、[crproxy](https://github.com/DaoCloud/crproxy)、[DaoCloud public-image-mirror](https://github.com/DaoCloud/public-image-mirror) 等项目。

<div align="center">

**Made with ❤️ by [Eason (sreyun)](https://github.com/sreyun)**

[🐙 GitHub](https://github.com/sreyun) | [📧 Email](mailto:bigdatasafe@gmail.com) | [📺 YouTube](https://youtube.com/@sreyun-dev) | [💖 Sponsor](https://github.com/sponsors/sreyun)

</div>
