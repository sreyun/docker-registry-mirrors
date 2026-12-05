# 🐳 Docker Registry Mirrors

> **海外容器镜像 → 华为云 SWR 同步服务**：提一个 Issue，几分钟后即可在国内高速、免登录拉取 Docker Hub / GHCR / GCR / Quay / registry.k8s.io 等仓库的镜像。
>
> 🤖 **AI 开发者友好**：vLLM、PyTorch、CUDA、Ollama 等大体积 AI 镜像同样适用，支持多架构。

<div align="center">

[![GitHub stars](https://img.shields.io/github/stars/sreyun/docker-registry-mirrors?style=for-the-badge&logo=github)](https://github.com/sreyun/docker-registry-mirrors/stargazers)
[![GitHub forks](https://img.shields.io/github/forks/sreyun/docker-registry-mirrors?style=for-the-badge&logo=github)](https://github.com/sreyun/docker-registry-mirrors/network/members)
[![Synced images](https://img.shields.io/github/issues-search/sreyun/docker-registry-mirrors?query=label%3A%22sync%20image%20succeeded%22&style=for-the-badge&label=已同步&color=success)](https://github.com/sreyun/docker-registry-mirrors/issues?q=label%3A%22sync+image+succeeded%22)
[![License](https://img.shields.io/github/license/sreyun/docker-registry-mirrors?style=for-the-badge&color=blue)](LICENSE)
[![GitHub Sponsors](https://img.shields.io/badge/Sponsor-%E2%9D%A4%EF%B8%8F-EA4AAA?style=for-the-badge&logo=github-sponsors)](https://github.com/sponsors/sreyun)
[![YouTube](https://img.shields.io/badge/YouTube-%E2%96%B6%EF%B8%8F-FF0000?style=for-the-badge&logo=youtube)](https://youtube.com/@sreyun-dev)

</div>

---

## 📑 目录

- [它是怎么工作的](#-它是怎么工作的)
- [快速开始：拉取已同步的镜像](#-快速开始拉取已同步的镜像)
- [请求同步新镜像](#-请求同步新镜像)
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

> 🔎 **镜像是否已同步？** 打开 [已同步镜像清单 IMAGES.md](IMAGES.md)，按 `Ctrl + F` 搜索镜像名（清单从 SWR 自动生成，每次同步后刷新）；没有就按下一节提交。脚本 / 工具可以读取机器可读版 [images.json](images.json)。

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

3. 在 **Issues → Labels** 中创建标签 `sync image`、`sync image succeeded`、`sync image failure`。
4. 用 Sync Image 模板提一个 Issue 测试。

**仓库结构**

| 路径 | 作用 |
|------|------|
| `.github/workflows/target-image-sync.yml` | Issue / `/retry` 评论 / 手动触发的镜像同步工作流 |
| `.github/workflows/update-index.yml` | 同步完成后从 SWR 生成 `IMAGES.md` 与 `images.json` |
| `.github/scripts/sync-image.sh` | 镜像名校验、权限判断、skopeo 复制、设为公开、回复结果 |
| `.github/scripts/swr-login.sh` | 由 AK/SK 计算 SWR 长期登录凭据并登录 |
| `.github/scripts/manifest_info.py` | 解析架构列表与镜像大小，用于回复 |
| `.github/scripts/build-index.py` | 调用 SWR API 生成已同步镜像清单 |
| `.github/scripts/install-tools.sh` | 安装 skopeo 与华为云 CLI |
| `.github/workflows/ks-v4.1.3-sync.yml` | KubeSphere v4.1.3 全套镜像的批量同步（手动触发） |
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
