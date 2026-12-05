<div align="center">

# docker-proxy

[![GitHub Issues](https://img.shields.io/github/issues/sreyun/docker-registry-mirrors.svg)](https://github.com/sreyun/docker-registry-mirrors/issues)
[![GitHub stars](https://img.shields.io/github/stars/sreyun/docker-registry-mirrors)](https://github.com/sreyun/docker-registry-mirrors/stargazers)
[![GitHub license](https://img.shields.io/github/license/sreyun/docker-registry-mirrors)](../LICENSE)

<p>基于 <a href="https://github.com/DaoCloud/crproxy">crproxy</a> 自建多平台容器镜像代理服务，支持 Docker Hub、GitHub、Google、k8s、Quay、Microsoft 等镜像仓库。</p>

</div><br>

> 💡 只需要偶尔拉几个镜像？不用自建，直接用 [SWR 同步服务](../README.md#-请求同步新镜像) 即可。

# 📝 准备工作

- 一台**境外**服务器，能正常访问 Docker Hub 等仓库，开放 80 / 443 端口。
- 一个域名（无需备案），并把 `@` 记录和 `*` 记录解析到该服务器（使用子域名别名时需要 `*` 记录）。
- 已安装 Docker 与 Docker Compose。

> ⚠️ 自建代理对外公开后任何人都能使用，流量费用由你承担。建议开启限速，或用 `--simple-auth-user` 加访问认证。

# 🚀 快速开始

## 方式一：基础版（自动 HTTPS）

1. 在服务器上新建 `docker-compose.yaml`：

```yaml
services:
  crproxy:
    image: ghcr.io/daocloud/crproxy/crproxy:v0.12.6
    container_name: crproxy
    restart: unless-stopped
    ports:
      - 80:8080
      - 443:8080
    command:
      - --acme-cache-dir=/tmp/acme
      - --acme-hosts=*
      - --default-registry=docker.io
    tmpfs:
      - /tmp/acme
    # 非必须：服务器无法直连上游仓库时配置
    # environment:
    #   - https_proxy=http://proxy:8080
    #   - http_proxy=http://proxy:8080
```

2. 启动：`docker compose up -d`

3. 拉取镜像：

```shell
docker pull 你的域名/hello-world
```

4. 也可以写进 `/etc/docker/daemon.json`（只对 Docker Hub 镜像生效）：

```json
{
  "registry-mirrors": ["https://你的域名"]
}
```

```shell
sudo systemctl daemon-reload && sudo systemctl restart docker
docker pull hello-world
```

## 方式二：进阶版（子域名别名 + 限速）

直接使用本目录的 [docker-compose-new.yaml](docker-compose-new.yaml)：

```shell
curl -fsSL -o docker-compose.yaml https://raw.githubusercontent.com/sreyun/docker-registry-mirrors/main/dockerproxy/docker-compose-new.yaml
sed -i 's/example\.com/你的域名/g' docker-compose.yaml
docker compose up -d
```

配置文件里还有几个可选项（Docker Hub 认证用户、访问认证、对象存储缓存），用法见文件中的注释。**账号、AK/SK 等凭据请写在同目录的 `.env` 文件里，用 `${变量}` 引用，不要直接写进 compose 文件或提交到仓库。**

使用方式见下方 [前缀替换](#前缀替换的-registry-参考)。

## 方式三：Sealos 部署（无需服务器和域名，个人低成本方案）

见 [Sealos/README.md](Sealos/README.md)。

<details>
<summary><strong>已停止维护的方式：一键脚本 / Render</strong></summary>

- `install/DockerProxy_Install.sh`：基于旧版 crproxy v0.1.0 + nginx-certbot，已不再维护，建议改用上面的 Compose 方式。
- [Render 部署](Render/README.md)：Render 免费实例会休眠，且教程依赖未经审计的第三方镜像，不再推荐。

</details>

# ✨ 教程

## 前缀替换的 Registry 参考

| 源站 | 替换为 |
|------|--------|
| cr.l5d.io | l5d.your_domain_name |
| docker.elastic.co | elastic.your_domain_name |
| docker.io | docker.your_domain_name |
| gcr.io | gcr.your_domain_name |
| ghcr.io | ghcr.your_domain_name |
| k8s.gcr.io | k8s-gcr.your_domain_name |
| registry.k8s.io | k8s.your_domain_name |
| mcr.microsoft.com | mcr.your_domain_name |
| nvcr.io | nvcr.your_domain_name |
| quay.io | quay.your_domain_name |
| registry.jujucharms.com | jujucharms.your_domain_name |

## 使用方法

以 Argo CD 清单为例：

```bash
wget https://raw.githubusercontent.com/argoproj/argo-cd/stable/manifests/install.yaml
grep -n image: install.yaml
#        image: quay.io/argoproj/argocd:v2.11.0
#        image: ghcr.io/dexidp/dex:v2.38.0
#        image: redis:7.0.14-alpine
```

### 方案一：替换前缀（支持所有仓库）

```bash
# docker.io（官方镜像省略了域名）
redis:7.0.14-alpine              →  docker.your_domain_name/redis:7.0.14-alpine
# quay.io
quay.io/argoproj/argocd:v2.11.0  →  quay.your_domain_name/argoproj/argocd:v2.11.0
# ghcr.io
ghcr.io/dexidp/dex:v2.38.0       →  ghcr.your_domain_name/dexidp/dex:v2.38.0
```

### 方案二：配置 registry-mirrors（仅 Docker Hub）

这种方式只能加速 Docker Hub；k8s.gcr.io、quay.io 等仓库仍需用方案一。

在 `/etc/docker/daemon.json` 中写入（文件不存在则新建）：

```json
{
  "registry-mirrors": ["https://docker.your_domain_name"]
}
```

## 感谢以下项目的付出

- [crproxy](https://github.com/DaoCloud/crproxy)
- [Docker-Proxy](https://github.com/dqzboy/Docker-Proxy)
- [kubesre/docker-registry-mirrors](https://github.com/kubesre/docker-registry-mirrors)
