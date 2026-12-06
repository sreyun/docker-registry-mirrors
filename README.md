# 🐳 Docker Registry Mirrors

> **海外资源 → 华为云 SWR 同步服务**：提一个 Issue，几分钟后即可在国内高速、免登录获取：
>
> - 🐳 **容器镜像**：Docker Hub / GHCR / GCR / Quay / registry.k8s.io 等，支持多架构
> - 🦙 **Ollama 模型**：qwen3、gpt-oss、deepseek-r1 等，一行命令下载后直接 `ollama run`
> - 🤗 **HuggingFace 模型**：下载后直接 `vllm serve`，配合同步好的 vLLM 镜像即可在国内部署推理服务
> - 📦 **GitHub Release 文件**：kubectl 插件、k9s、各种 CLI 工具的安装包
>
> 🏠 **可自托管**：Fork 后一条命令完成初始化，同步到你自己的华为云，还可以同时复制到阿里云 ACR、腾讯云 TCR、Harbor 或内网仓库；也可以不依赖 GitHub，用 [docker compose 私有化部署](#-私有化部署docker-compose)。HuggingFace 模型按 [CNCF ModelPack](https://github.com/modelpack/model-spec) 规范存放，可以和 modctl 等工具直接配合使用。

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
- [私有化部署（docker compose）](#-私有化部署docker-compose)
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
| `swr-mirror check <名称或地址>...` | 检查上游是否存在；写错时给出纠正建议（漏写用户名、近似标签、近似版本或文件名） |
| `swr-mirror request <名称或地址>...` | 先检查上游，再在浏览器中打开已填好标题的同步请求，自动选择模板；设置了 `SWR_MIRROR_SERVER` 时直接提交到[私有化同步服务](#-私有化部署docker-compose)（`--wait` 等待完成） |
| `swr-mirror serve` | 运行私有化同步服务（通常用 docker compose 部署） |

- **多源回退**：已同步的内容优先从国内镜像仓库下载，并逐个校验 sha256；没同步的自动换下一个来源，不用等同步。`--source` 可以指定只用某个来源，例如 `--source modelscope`。
- **下载更稳更快**：大文件分段并行下载（`-c` 设置连接数，默认 4），`hf` 还会同时下载多个文件（`-j`，默认 3）。中断后重新运行会断点续传；只对网络中断、超时、429、5xx 这类临时错误按指数退避重试。
- HuggingFace 地址默认 `https://hf-mirror.com`，可以用 `--hf-endpoint` 或环境变量 `HF_ENDPOINT` 修改；受限（gated）模型可以设置 `HF_TOKEN`。
- `--mirror <域名>/<命名空间>`（或环境变量 `SWR_MIRROR`）切换到你 Fork 后自己的镜像仓库，内网 HTTP 仓库写成 `http://<地址>/<命名空间>`。认证走标准 Registry 流程，不绑定华为云；需要登录的仓库设置 `SWR_MIRROR_USERNAME` / `SWR_MIRROR_PASSWORD`。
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

**提交前自动检查**：同步开始前会先确认上游确实存在。名字写错（比如 Docker Hub 非官方镜像漏写用户名、标签不存在）时，机器人会跳过该项，并在 Issue 里给出"你要的是不是"的建议，例如：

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
- 清单符合 [CNCF ModelPack](https://github.com/modelpack/model-spec) 规范：每层按用途标记为权重、权重配置、文档或代码，config 记录来源、提交与许可证。因此也可以直接用 ModelPack 生态的工具，例如只下载部分文件：

  ```bash
  modctl fetch swr.cn-east-3.myhuaweicloud.com/sreyun/models/huggingface.co/qwen/qwen3-0.6b:main \
    --output ./Qwen3-0.6B --patterns '*.json'
  ```

  v1.1 及以前同步的模型，再次同步时会复用已有文件，自动升级为 ModelPack 格式。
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

想同步到自己的云账号（自定义命名空间、团队私有使用、或同步进内网仓库）：

1. Fork 本仓库，在华为云 [SWR 控制台](https://console.huaweicloud.com/swr/) 创建组织（即命名空间）。
2. 在 Fork 出来的仓库目录里运行一键初始化（需要已登录的 [GitHub CLI](https://cli.github.com/)）：

   ```bash
   bash tools/setup-fork.sh --registry swr.cn-east-3.myhuaweicloud.com --namespace <你的组织名>
   ```

   它会开启 Issues 与 Actions（Fork 默认关闭）、创建 9 个同步标签、设置仓库变量，并提示录入缺少的密钥（输入不回显）。
3. 用 Sync Image 模板提一个 Issue 测试，例如标题 `docker.io/library/busybox:1.37`。

**配置项**（脚本会自动设置，也可以在 **Settings → Secrets and variables → Actions** 手动维护）：

| 名称 | 类型 | 说明 |
|------|------|------|
| `HW_ACCESS_KEY` / `HW_SECRET_KEY` | Secret | 华为云 AK / SK，建议使用只授予 SWR 权限的 IAM 子用户；只交给本仓库源码编译的 swr-mirror 使用 |
| `REGISTRY` | Variable | SWR 地址，如 `swr.cn-east-3.myhuaweicloud.com` |
| `NAMESPACE` | Variable | SWR 组织名 |
| `ALLOW_PUBLIC_SYNC` | Variable（可选） | `true` 时允许任何人通过 Issue 触发同步（默认只允许仓库成员） |
| `HF_MAX_GB` | Variable（可选） | 单个 HuggingFace 模型的大小上限，默认 40 |
| `EXTRA_REGISTRY` / `EXTRA_NAMESPACE` | Variable（可选） | 额外同步目标，见下文 |
| `EXTRA_LAYOUT` | Variable（可选） | `nested`（默认）或 `flat` |
| `EXTRA_USERNAME` / `EXTRA_PASSWORD` | Secret（可选） | 额外同步目标的登录凭据 |

> 从旧版本升级的 Fork：`REGISTRY`、`NAMESPACE` 已从 Secret 改为 Variable（它们不是敏感信息，存为 Secret 会导致日志里仓库名被打码），请重新运行 `setup-fork.sh` 或手动添加这两个变量。

### 额外同步目标：阿里云 ACR / 腾讯云 TCR / Harbor / 内网仓库

主目标（华为云 SWR）同步成功后，再用 `oras copy` 把同一份内容原样复制到另一个镜像仓库，摘要保持不变，镜像（含多架构）、Ollama 模型、文件、HuggingFace 模型都适用。复制失败只会在回复里标出警告，不影响主目标。

```bash
bash tools/setup-fork.sh --registry swr.cn-east-3.myhuaweicloud.com --namespace myorg \
  --extra-registry registry.cn-hangzhou.aliyuncs.com --extra-namespace myorg --extra-layout flat
```

- 阿里云 ACR、腾讯云 TCR 的个人版一般不支持多级仓库名，用 `--extra-layout flat`：`docker.io/library/nginx` 存为 `docker.io_library_nginx`。企业版和 Harbor 可以用默认的 `nested`。
- 目标仓库是否公开由对应平台控制：阿里云可在命名空间设置里把"默认仓库类型"设为公开。
- 个人版仓库是否接受文件、模型这类 OCI 制品因平台而异，不接受时只会出现警告。

### 批量同步与存储报告

- **Batch Image Sync**（`batch-sync.yml`）：按 `.github/sync-lists/` 下的列表文件批量同步，可以指定目标仓库、命名空间以及是否去掉源域名。默认同步 KubeSphere v4.1.3 全套镜像到 `swr.cn-east-2.myhuaweicloud.com/ks/`。
- **SWR Storage Report**（`swr-cleanup.yml`）：每月生成同步内容的存储占用报告，列出长期未更新的标签。手动运行并勾选 `apply` 才会删除；只处理同步来的仓库，命名空间里你自己推送的镜像不会被列出或删除。

**仓库结构**

| 路径 | 作用 |
|------|------|
| `.github/workflows/target-image-sync.yml` | 镜像与 Ollama 模型同步（Issue / `/retry` 评论 / 手动触发） |
| `.github/workflows/file-sync.yml` | GitHub Release 文件同步 |
| `.github/workflows/hf-sync.yml` | HuggingFace 模型同步（CNCF ModelPack 格式） |
| `.github/workflows/batch-sync.yml`、`.github/sync-lists/` | 按列表文件批量同步（默认 KubeSphere v4.1.3） |
| `.github/workflows/update-index.yml` | 同步完成后生成 `IMAGES.md` 与 `images.json` |
| `.github/workflows/swr-cleanup.yml` | 存储占用报告与过期标签清理（默认只报告） |
| `.github/workflows/release.yml` | 推送 `v*` 标签时构建并发布安装包，同步到国内镜像仓库 |
| `.github/workflows/go-ci.yml` | Go 测试、交叉编译与联网冒烟测试 |
| `.github/workflows/server-ci.yml` | 私有化部署端到端测试（docker compose） |
| `.github/actions/swr-mirror/` | 从当前提交编译 swr-mirror，供各工作流使用 |
| `.github/scripts/sync-image.sh`、`sync-file.sh`、`sync-hf.sh` | 各类同步流程：校验、复制、设为公开、回复结果 |
| `.github/scripts/common.sh` | 共用函数：回复、权限、上游检查、额外目标 |
| `.github/scripts/extra-target.sh` | 复制到额外同步目标 |
| `.github/scripts/swr-login.sh` | 由 AK/SK 计算 SWR 长期登录凭据并登录 |
| `.github/scripts/build-index.py` | 生成已同步清单 |
| `.github/scripts/install-tools.sh` | 安装 skopeo 与 oras（校验 sha256） |
| `cmd/swr-mirror/` | 命令行工具，以及工作流使用的内部命令（`normalize`、`check`、`swr`、`modelpack`、`manifest-info`） |
| `internal/server`、`Dockerfile`、`deploy/` | 私有化同步服务（`swr-mirror serve`）、服务镜像与 docker compose 部署文件 |
| `internal/names` | 名称规范化：命令行工具与同步工作流共用的唯一实现 |
| `internal/upstream` | 上游存在性检查与纠正建议 |
| `internal/huaweicloud` | SWR 管理接口（AK/SK 签名），取代华为云 CLI |
| `internal/modelpack` | CNCF ModelPack 清单生成 |
| `internal/registry`、`internal/download`、`internal/hfsource` | Registry 客户端、下载引擎、多源模型列表 |
| `.goreleaser.yaml`、`packaging/windows/` | 打包配置：zip / tar.gz / deb / rpm / apk 与 MSI |
| `tools/install.sh`、`tools/install.ps1` | 一行命令安装 swr-mirror |
| `tools/setup-fork.sh` | Fork 后一键初始化 |
| `tools/*-pull.sh` | 不安装程序时使用的下载脚本 |
| `dockerproxy/` | 自建实时镜像代理的部署文档 |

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

服务器需要 Docker 与 Docker Compose v2.23 及以上。所需镜像都已同步到华为云 SWR，国内可以直接拉取。

```bash
mkdir swr-mirror && cd swr-mirror
base=https://cdn.jsdelivr.net/gh/sreyun/docker-registry-mirrors@main/deploy
curl -fsSL -o docker-compose.yml $base/docker-compose.yml
curl -fsSL -o .env $base/.env.example
vi .env                        # 按需修改：代理、目标仓库、管理令牌等
docker compose up -d
docker compose exec server cat /data/admin-token   # 没有设置 ADMIN_TOKEN 时自动生成的管理令牌
```

浏览器打开 `http://<服务器>:8080`，右上角填入管理令牌，就可以提交同步、查看实时日志和已同步内容：

- 一次可以混合填写镜像、Ollama 模型、HuggingFace 模型和 GitHub Release 地址，按类别分别建任务。
- 同步前同样会检查上游，写错名字时给出建议；任务可以取消、重新同步，服务重启后未完成的任务会自动续跑。
- 同步逻辑与 GitHub 版完全相同（执行的就是同一套脚本），结果页给出拉取命令。

### 客户端

```bash
export SWR_MIRROR_SERVER=http://<服务器>:8080
export SWR_MIRROR_TOKEN=<管理令牌>          # 只有提交同步请求需要

swr-mirror request --wait vllm/vllm-openai:latest   # 提交到私有服务并等待完成
swr-mirror image vllm/vllm-openai:latest            # 镜像仓库地址自动从服务获取
swr-mirror hf Qwen/Qwen3-0.6B
swr-mirror search vllm
```

内网机器访问不了 GitHub 时，可以直接从同步服务下载命令行工具：`http://<服务器>:8080/dl/swr-mirror-linux-amd64`（网页「客户端」页列出了全部平台）。`hf-pull.sh` 等下载脚本也由服务提供：`http://<服务器>:8080/tools/`。

自带仓库使用 HTTP。Docker 默认只允许 `localhost` 走 HTTP，其他机器需要在 `/etc/docker/daemon.json` 中加入 `"insecure-registries": ["<服务器>:5000"]` 后重启 Docker；正式使用建议在前面加一层 HTTPS 反向代理，并设置 `PUBLIC_REGISTRY`。

### 配置

全部配置在 `.env` 中，常用项：

| 变量 | 说明 |
|------|------|
| `ADMIN_TOKEN` | 管理令牌；留空自动生成，保存在数据卷的 `/data/admin-token` |
| `READ_AUTH` | `true` 时查看任务和已同步内容也需要令牌 |
| `HTTP_PROXY` / `HTTPS_PROXY` / `NO_PROXY` | 访问上游用的代理；目标仓库与本机自动排除 |
| `DOCKERHUB_MIRROR` | 没有代理时使用的 Docker Hub 镜像源 |
| `HF_ENDPOINT` / `HF_TOKEN` | HuggingFace 地址（如 `https://hf-mirror.com`）与受限模型令牌 |
| `GITHUB_PROXY` | GitHub 下载加速前缀 |
| `REGISTRY` / `NAMESPACE` | 目标仓库，默认自带的 `registry:5000`、命名空间 `mirror` |
| `REGISTRY_USERNAME` / `REGISTRY_PASSWORD` | 目标仓库登录凭据；华为云 SWR 也可以只填 `HW_AK` / `HW_SK` |
| `REGISTRY_PLAIN_HTTP` / `REGISTRY_INSECURE` | 目标仓库使用 HTTP / 自签名证书 |
| `PUBLIC_REGISTRY` / `PUBLIC_URL` | 客户端看到的仓库地址与服务地址；留空时按访问地址推算 |
| `EXTRA_*` | 额外同步目标，与 GitHub 版相同 |
| `WORKERS` / `JOB_TIMEOUT_HOURS` | 并发任务数、单个任务最长时间 |

**改用已有仓库**：清空 `COMPOSE_PROFILES`（不再启动自带仓库），设置 `REGISTRY`、`NAMESPACE`、登录凭据，并把 `REGISTRY_PLAIN_HTTP` 改为 `false`。目标是华为云 SWR 时，同步的仓库会自动设为公开；其他仓库的访问权限由仓库自身控制。

**安全设计**

- 自带仓库拆成两个容器共用一份存储：可写的只在 compose 内部网络可见，对外的 5000 端口只读，局域网内的机器无法往仓库里推送。
- 提交、重试、取消任务需要管理令牌；同步脚本拿不到管理令牌与仓库密码（通过只有服务可读的凭据文件登录）。
- 输入的校验与 GitHub 版相同：只经环境变量传给脚本、严格的正则校验，不会拼进命令。
- 服务以非 root 用户运行；大文件下载到数据卷，不占用容器层。

**自行构建镜像**：`docker build -t swr-mirror-server .`（在仓库根目录），然后把 `.env` 里的 `SERVER_IMAGE` 改成 `swr-mirror-server`。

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
