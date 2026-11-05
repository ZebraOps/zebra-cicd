<div align="center">
  <h1>Zebra-CICD</h1>
  <span>中文 | <a href="./README.en.md">English</a></span>
</div>

## 📖 项目简介

Zebra-CICD 是 ZebraOps 云原生运维平台的 CI/CD 管理服务，基于 Go 1.25 + Gin 开发。它统一管理代码仓库、构建模板、镜像仓库、部署模板、环境及 Kubernetes 集群，通过 Jenkins 触发构建、Harbor 存储镜像、Kubernetes 执行部署，并将整个流程编排为异步任务队列（Redis + Asynq），同时提供 WebSocket 实时推送构建日志。

## ✨ 功能特性

- **多资源管理**：代码仓库、应用服务、构建/部署模板、云厂商、镜像仓库、环境、K8s 集群、Linux 主机一站式管理
- **全链路部署**：GitLab 拉取代码 → Jenkins 触发构建 → Harbor 推送镜像 → Kubernetes 滚动发布
- **异步任务队列**：基于 Redis + Asynq，支持并发部署任务与指数退避重试
- **WebSocket 日志**：实时推送 Jenkins 构建日志至前端
- **Nacos 配置中心**：可选集成 Nacos，动态下发数据库连接、Token 等敏感配置
- **链路追踪**：集成 OpenZipkin，记录跨服务调用链路
- **结构化日志**：Zap + Lumberjack，支持 JSON 格式日志及自动轮转
- **接口文档**：Swagger UI，访问 `/docs`

## 📌 两个容易踩的规则（2026-11 修复）

**1. 部署时只替换镜像 tag，不改动 registry 端口与 digest**

| 输入 | 新 tag | 结果 |
|---|---|---|
| `zebra/api:1.0` | `20241104` | `zebra/api:20241104` |
| `registry:5000/zebra/api:1.0` | `20241104` | `registry:5000/zebra/api:20241104` |
| `api@sha256:deadbeef` | `20241104` | `api:20241104`（digest 先剥掉） |

判定规则：`@` 之后是 digest 先剥；只有**最后一个 `/` 之后**的冒号才算 tag 分隔符。
旧实现用 `strings.Split(image, ":")[0]`，把带端口 registry 改成了 `registry:20241104`，会拉错镜像。

**2. Jenkins Job 的三个参数默认值分别对应分支 / 仓库 / tag**

| 参数 | 默认值来源 |
|---|---|
| `TARGET_BRANCH` | 构建分支 |
| `Repo_URL` | 仓库地址 |
| `Tag` | 镜像 tag |

旧实现 Sprintf 参数整体错位一格（描述拿到分支、`TARGET_BRANCH` 拿到仓库 URL），
且模板里 `Tag` 的 `defaultValue` 根本没有占位符。值里的 `&`、尖括号现在会做 XML 文本转义。

## 🛠️ 技术栈

| 类别         | 组件                                          |
| ------------ | --------------------------------------------- |
| 后端框架     | Go 1.25 + Gin                                 |
| 数据库       | PostgreSQL + GORM v2                          |
| 任务队列     | Redis + Asynq（hibiken/asynq）                |
| 配置管理     | Viper（YAML 文件 + 环境变量）+ Nacos（可选）  |
| 日志         | Zap + Lumberjack                              |
| 外部集成     | GitLab API、Jenkins API、Harbor API、K8s SDK  |
| 实时通信     | WebSocket（gorilla/websocket）                |
| 链路追踪     | OpenZipkin（openzipkin/zipkin-go）            |
| API 文档     | Swaggo + Swagger UI                           |

## 🧭 在 ZebraOps 中的位置

发布与执行中枢：连着 GitLab（代码）、Jenkins（流水线）、Harbor/Registry（镜像）、Kubernetes（运行时）、Linux 机器（部署目标）。

**AI 层的接入方式**：小马通过 MCP 调用本服务的 REST 接口完成「看一眼 / 改一下」，每个写操作都套了三道闸：

1. **dry-run**：先算一遍影响，不落库。
2. **人工审批**：审批单进 `agent_approval`，人批准后才执行。
3. **Verify + 回滚**：执行后回查真实状态，`rollback_rules.yaml` 白名单字段支持撤回。

写操作验证规则共 **92 条**：strong 38（断言具体值）/ medium 13（用返回 id 回查）/ weak 41（只证明接口通）；3 个明确不可验证（`cicd_servers.exec`、`cicd_k8s.connect`、`cicd_linux_machines.connect`，需要目标机上才看得到结果）。

---

## 🌳 目录结构

```text
ZebraCICD/
├── config/               # 配置加载（Viper）
│   ├── config.go         #   Config 结构体定义与环境变量映射
│   └── configs.yaml      #   本地默认配置
├── docs/                 # Swagger 文档（swag init 生成）
├── internal/
│   ├── api/              # Gin 路由注册 & 请求绑定
│   ├── core/             # 外部系统客户端（GitLab / Jenkins / Harbor / K8s）
│   ├── handler/          # GORM 数据库 CRUD
│   ├── model/            # 数据模型（GORM + JSON）
│   ├── service/          # 业务编排（构建、部署、应用等）
│   ├── types/            # 公共类型与统一响应结构
│   └── worker/           # Asynq Worker（异步部署任务处理）
├── pkg/
│   ├── log/              # Zap 日志初始化封装
│   ├── middleware/       # 请求日志中间件
│   ├── nacos/            # Nacos 客户端 & 配置加载器
│   ├── queue/            # Asynq Client / Server 封装
│   ├── ssh/              # SSH 客户端（Linux 主机操作）
│   └── timeutil/         # 时间工具（JSON 序列化格式）
├── scripts/              # 辅助脚本
├── main.go               # 服务入口
└── go.mod
```

## ⚡ 快速开始

### 前置依赖

- Go 1.25+
- PostgreSQL（服务运行时自动建表）
- Redis（任务队列，默认 `localhost:6379`）

### 配置

所有配置均可通过 `config/configs.yaml` 或环境变量覆盖，环境变量前缀为 `ZEBRA_`：

| 配置项（YAML 路径）         | 环境变量                  | 说明                 | 默认值                        |
| --------------------------- | ------------------------- | -------------------- | ----------------------------- |
| `app.Port`                  | `ZEBRA_APP_PORT`          | 服务端口             | `4123`                        |
| `app.DatabaseURL`           | `ZEBRA_APP_DATABASEURL`   | PostgreSQL 连接串    | —                             |
| `app.GitLabToken`           | `ZEBRA_APP_GITLABTOKEN`   | GitLab Private Token | —                             |
| `app.GitLabURL`             | `ZEBRA_APP_GITLABURL`     | GitLab 地址          | `https://gitlab.com`          |
| `app.HarborURL`             | `ZEBRA_APP_HARBORURL`     | Harbor 镜像仓库地址  | —                             |
| `app.JenkinsURL`            | `ZEBRA_APP_JENKINSURL`    | Jenkins 地址         | —                             |
| `app.JenkinsUser`           | `ZEBRA_APP_JENKINSUSER`   | Jenkins 用户名       | —                             |
| `app.JenkinsPass`           | `ZEBRA_APP_JENKINSPASS`   | Jenkins 密码/Token   | —                             |
| `redis.addr`                | `ZEBRA_REDIS_ADDR`        | Redis 地址           | —                             |
| `redis.password`            | `ZEBRA_REDIS_PASSWORD`    | Redis 密码           | —                             |
| `worker.concurrency`        | `ZEBRA_WORKER_CONCURRENCY`| Worker 并发数        | `3`                           |

### 运行

```sh
# 1. 下载依赖
go mod tidy

# 2. 修改 config/configs.yaml 填入数据库、GitLab、Jenkins、Harbor 信息
# 3. 启动服务
go run main.go

# 或使用启动脚本（会自动配置 Nacos 相关环境变量）
./start.sh
```

服务启动后访问：
- API 文档：http://127.0.0.1:4123/docs
- Swagger JSON：http://127.0.0.1:4123/docs/swagger.json

### 更新 Swagger 文档

```sh
go install github.com/swaggo/swag/cmd/swag@latest
swag init -g main.go
```

## 🔧 Nacos 配置中心（可选）

配置 Nacos 后，服务启动时将从 Nacos 拉取数据库连接串、GitLab Token 等敏感配置，覆盖本地 `configs.yaml`。

```sh
export NACOS_SERVER_ADDR="localhost:8848"
export NACOS_NAMESPACE="zebra-dev"   # 留空则使用 public 命名空间
export NACOS_USERNAME="nacos"
export NACOS_PASSWORD="nacos"
export NACOS_GROUP="DEFAULT_GROUP"
```

未设置 `NACOS_SERVER_ADDR` 时，Nacos 集成自动跳过，服务仅使用本地配置。

## ☸️ 对接 Kubernetes 集群

通过前端或 API 将集群的 `apiServer`、`token`、`CA 证书` 录入系统，部署时自动获取客户端。

首次接入集群，需创建专用 ServiceAccount 并获取 Token：

```yaml
apiVersion: v1
kind: ServiceAccount
metadata:
  name: zebra-sa
  namespace: default
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata:
  name: zebra-cluster-role
rules:
  - apiGroups: [""]
    resources: ["nodes", "pods", "services", "namespaces", "configmaps", "secrets", "events", "jobs", "cronjobs"]
    verbs: ["create", "get", "list", "watch", "update", "patch", "delete"]
  - apiGroups: ["apps"]
    resources: ["deployments", "statefulsets", "daemonsets"]
    verbs: ["create", "get", "list", "watch", "update", "patch", "delete"]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata:
  name: zebra-cluster-binding
subjects:
  - kind: ServiceAccount
    name: zebra-sa
    namespace: default
roleRef:
  kind: ClusterRole
  name: zebra-cluster-role
  apiGroup: rbac.authorization.k8s.io
```

```sh
# 获取 Token（Kubernetes 1.24 以下）
SECRET_NAME=$(kubectl get serviceaccount zebra-sa -o jsonpath='{.secrets[0].name}')
kubectl get secret $SECRET_NAME -o jsonpath='{.data.token}' | base64 -d

# Kubernetes 1.24+
kubectl create token zebra-sa --duration=87600h
```

## 🤝 贡献指南

欢迎提交 Pull Request，请确保：

- 代码通过 `go fmt` 格式化
- 新增 API 已更新 Swagger 注释并执行 `swag init`
- 关键业务逻辑有单元测试覆盖

如有问题请在 [Issues](https://gitlab.com/zebra-ops/zebra-cicd/issues) 提交。

## 💬 联系方式

- 邮箱：iamnumachen@gmail.com
- GitHub Issue：[提交问题](https://gitlab.com/zebra-ops/zebra-cicd/issues/new)

## 📄 License

[MIT](LICENSE)

## 🧪 测试与质量现状

- **无 Go 单元测试**。`go build ./...` 必须通过（`GOTMPDIR` 指向本地临时目录，Windows 下偶发权限问题）。
- 写操作验证规则有守护测试：`ZebraAgent/tests/test_verify_coverage.py`（每条写操作必须有规则或明确标注不可验证）。
- 真实链路验证：kind 集群（context `kind-zebra`）上做过删 Pod、Deployment 滚动重启、改应用（`/readyz` → `/healthz`）等端到端演练，含审批与回滚。

## ⚠️ 已知限制

- **3 个写操作不可验证**（exec / connect 类），只能靠人看。
- **41 条 weak 验证**：只证明「接口通了」，没证明「结果对了」。
- **Jenkins 集成强依赖网络可达**，超时/凭据错误都表现为笼统的 500。
- **无并发控制**：两个审批单同时改同一个应用，后执行的覆盖前者。

---

## 🔐 凭据与配置

本仓库**不含任何真实凭据**：

- `.env` / `deploy/local/stack.env` 已从版本库移除并加入 `.gitignore`，只保留 `.env.example` / `stack.env.example` 模板。
- 配置文件（`config/configs.yaml`）中的 `DatabaseURL`、`JWTSecret`、`JenkinsPass`、`GitLabToken`、`redis.password` 等字段已清空，一律由环境变量注入。
- 需要本地运行时：`cp .env.example .env` 后填自己的值。

| 变量 | 用途 |
|---|---|
| `SECRET_KEY` / `ZEBRA_GW_APP_JWTSECRET` | JWT 签名密钥，RBAC 与 Gateway 必须一致 |
| `PG_*` / `ZEBRA_APP_DATABASEURL` | PostgreSQL 连接 |
| `ZEBRA_APP_JENKINSPASS`、`ZEBRA_APP_GITLABTOKEN` | 外部系统凭据 |

> 历史提交里可能仍残留早期明文口令。仓库为私有，但**建议轮换** Jenkins / GitLab / PG 口令，并把轮换后的值只放在本地 `.env`。

## 🔗 相关仓库

平台按仓库拆分，均托管在私有 GitLab（ZebraOps 组）：

| 仓库 | 角色 |
|---|---|
| [ZebraAdmin](https://gitlab.com/zebra-ops/zebra-admin) | 前端控制台 |
| [ZebraGateway](https://gitlab.com/zebra-ops/zebra-gateway) | API 网关（鉴权 + 反向代理） |
| [ZebraRBAC](https://gitlab.com/zebra-ops/zebra-rbac) | 身份与权限中心 |
| [ZebraCICD](https://gitlab.com/zebra-ops/zebra-cicd) | 发布 / K8s 执行中枢 |
| [ZebraRAG](https://gitlab.com/zebra-ops/zebra-rag) | 知识库与检索 |
| [ZebraAgent](https://gitlab.com/zebra-ops/zebra-agent) | AI 层：MCP 工具面 + 小马助手 |

## 📚 文档

- 设计系统与前端规范：`DESIGN.md`
- 平台总览、AI Native 改造记录、运维手册：Notion「ZebraOps」空间
- 本机落地笔记（含踩坑记录）：Obsidian vault `NumaStudio/300_Engineering/zebra-ops/`
