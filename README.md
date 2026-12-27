<div align="center">
  <h1>Zebra-CICD</h1>
  <span>中文 | <a href="./README.en.md">English</a></span>
</div>

<!-- zebra-platform-map: 各仓库同一份，改一处要跟着改其余 10 个 -->
> **ZebraOps 平台仓库导航（11 个公开仓，Apache-2.0）。** 官网 <https://zops.org.cn> · 系统文档 <https://zops.org.cn/docs> · 一条命令起全套演示见 [zebraops](https://github.com/ZebraOps/zebraops)（源仓 [ZebraDemo](https://github.com/ZebraOps/zebra-demo)）

| 仓库 / 服务 | 职责 | 端口 |
| --- | --- | --- |
| [ZebraGateway](https://github.com/ZebraOps/zebra-gateway) | 唯一入口：JWT 认证、动态路由、白名单、访问日志 | 4121 |
| [ZebraRBAC](https://github.com/ZebraOps/zebra-rbac) | 用户 / 部门 / 角色 / 权限点 / 菜单树 | 4122 |
| [**ZebraCICD**](https://github.com/ZebraOps/zebra-cicd) | 应用、构建、发布、K8s 集群与主机 | 4123 |
| [ZebraRAG](https://github.com/ZebraOps/zebra-rag) | 知识库、切片、检索、评测 | 4124 |
| [ZebraAgent](https://github.com/ZebraOps/zebra-agent) | 智能体控制面、MCP 工具面、小马助手 | 4125 / 4126 |
| [ZebraAlert](https://github.com/ZebraOps/zebra-alert) | 告警接入、归一、降噪、值班、事件 | 4127 |
| [ZebraJob](https://github.com/ZebraOps/zebra-job) | 调度内核、多步编排、审批、重试 | 4128 |
| [ZebraAdmin](https://github.com/ZebraOps/zebra-admin) | 管理控制台（React，唯一前端） | 4120 |
| [ZebraWeb](https://github.com/ZebraOps/zebra-web) | 对外官网与系统文档（静态多页，双语） | — |
| [ZebraDemo](https://github.com/ZebraOps/zebra-demo) | 一键演示栈源仓（13 容器编排、种子、验收） | 8080 (demo) |
| [zebraops](https://github.com/ZebraOps/zebraops) | 项目门面、架构与运维总文档、同步演示栈 | — |

## 📖 项目简介

Zebra-CICD 是 ZebraOps 云原生运维平台的 CI/CD 与基础设施执行中枢，基于 Go 1.25 + Gin 开发。它统一管理代码仓库、构建模板、镜像仓库、部署模板、环境、Kubernetes 集群及 Linux 主机，通过 Jenkins 触发构建、Harbor 存储镜像、Kubernetes 执行部署，并将整个流程编排为异步任务队列（Redis + Asynq）；构建日志通过 HTTP 轮询（`GET /api/deploys/:id/logs`）拉取，WebSocket 专用于 K8s Pod 与 Linux 主机的交互式终端。

## ✨ 功能特性

- **多资源管理**：代码仓库、应用服务、构建/部署模板、云厂商、镜像仓库、环境、K8s 集群、Linux 主机一站式管理
- **全链路部署**：GitLab 拉取代码 → Jenkins 触发构建 → Harbor 推送镜像 → Kubernetes 滚动发布
- **异步任务队列**：基于 Redis + Asynq；部署任务**不自动重试**（重跑会重复构建、状态来回翻），失败即终态，由人工或自动回滚处理
- **应用 × 环境驱动**：发布参数由部署配置解析（模板/镜像/集群/命名空间），缺项直接阻断
- **就绪即健康**：等 Deployment 真正就绪，再经 API Server Pod proxy（HTTP 探针）或 Pod 内 SPDY `exec` 探针校验应用自身（状态码/响应体/请求头或退出码均可配）
- **可回滚可取消**：记录版本与改动资源；可回滚到任意历史版本、可取消进行中任务
- **发布后观察窗自动护航**：非回滚生产/业务发布成功后自动进入观察窗（`deploy_guard.py`，默认 10 分钟），若期间触发该服务未静默 P0/P1 告警，自动计算 YAML 快照差异并生成人工回滚审批单；生产发布审批与 AI 写审批、作业审批统一汇聚于 `ZebraAdmin` 三合一审批中心（`/agent/approvals`），支持导出 SHA-256 证据回执
- **批量发布**：同一环境多应用串行执行，失败即停或继续可配，支持未完成项重排顺序（`reorder`）与从失败项继续重试（`retry`）
- **可审计**：任务发起人、状态迁移、部署配置变更（含改动后快照）全部落库
- **按 tag 下发 + digest 留痕**：部署用的是 `repo:tag`（人一眼看出是哪次构建），同时解析 manifest digest 写进任务记录与 Pod 模板注解（`zebraops.io/image-tag` / `image-digest` / `deployed-at` / `deploy-task`）。看版本用 tag，核对「声明态 = 运行态」用 digest——曾整体改成按 digest 下发，一致性最好但镜像串里看不出构建时间，权衡后改回 tag 下发
- **代码仓库服务**：配置管理下统一管理 Git 站点（本地/云上），配完可测连通性并一键同步或按需导入仓库
- **构建日志与交互终端**：构建日志走 HTTP 拉取与前端轮询（`GET /api/deploys/:id/logs`）；WebSocket 专用于 K8s 容器终端与 Linux 主机 SSH 终端
- **Nacos 配置中心**：可选集成 Nacos，动态下发数据库连接、Token 等敏感配置
- **凭据字段级加密**：K8s Token/CA、Git Token、镜像仓库口令、SSH 密码/私钥在落库前经 GORM Hook 自动做 `AES-256-GCM` 加密
- **结构化日志与指标**：Zap + Lumberjack JSON 日志轮转，以及 Prometheus 发布与 HTTP 指标（`GET /metrics`）
- **接口文档**：Swagger UI，访问 `/docs`

## 🚀 发布能力（应用 × 环境驱动）

发布参数不再靠人填：每个「应用 × 环境」在「应用管理 → 部署配置」里定好 Jenkins 任务、构建/部署模板、镜像、
目标集群与命名空间；发布时只选应用 + 环境，后端由 `DeployPreflight` 解析出全部参数，有缺失项直接阻断，
不会等到 apply 才报错。

### 一次发布做了什么

```text
解析 preflight → 建任务（并发互斥）→ Jenkins 构建 → 推送 Harbor
→ 渲染模板 → Server-Side Apply → 等 Pod 就绪 → 健康检查 → 记录改动资源
```

| 环节 | 行为 |
|---|---|
| 并发互斥 | 同一「应用 × 环境」只允许一条进行中任务；应用层预检查 + 部分唯一索引兜底 |
| 就绪等待 | 默认 180s（`ZEBRA_DEPLOY_ROLLOUT_TIMEOUT_SECONDS`），每 10s 把进度写进任务说明 |
| 快速失败 | ImagePullBackOff / ErrImagePull / CrashLoopBackOff / CreateContainerConfigError 不空等超时；只认**当前 ReplicaSet** 的 Pod，旧 RS 的坏 Pod 不会误伤新发布 |
| 健康检查 | Pod 就绪后经 API Server 的 Pod proxy 探应用自身（判定条件见下） |
| 改动记录 | 记录本次实际改了哪些资源 |
| 失败处理 | 状态落 FAILED 并写明原因；可选自动回滚到上一个成功版本 |
| 重试 | **不自动重试**（`asynq.MaxRetry(0)`）：重跑会重复构建、状态在 BUILDING/FAILED 间来回翻、还会重复触发自动回滚 |

### 生产发布：审批闸门

`environments.type = prod` 的发布不会直接进队列，而是落到 `PENDING_APPROVAL` 并生成一条
`deploy_approvals`（默认 30 分钟有效，`cicd.approval.timeout_minutes` 可调）。

- **不能自己批自己**：发起人（`requested_by`）调批准被拦，返回 400
- **审批期间不入队**：避免占资源，也避免和「同应用同环境互斥」叠加把环境锁死
- **超时真的改状态**：sweeper 每分钟落成 `CANCELLED`（不是只在前端标「已过期」——
  状态不改就会一直卡在互斥列表里，整个环境发不出去）
- 拒绝 / 超时都写明原因；接口：`GET /api/approvals`（待审批列表）、`GET /api/deploys/:id/approval`（单条任务审批详情与剩余有效期）、`POST /api/deploys/:id/approve` · `/reject`
- 列表页对 `PENDING_APPROVAL` 行内给「批准/拒绝」，同时该审批单（`deploy_approvals`）也会统一展示在 `ZebraAdmin` **三合一审批中心**（`/agent/approvals`，汇聚 AI 动作审批、作业审批与生产发布审批），支持导出带 SHA-256 校验摘要的 **Evidence Receipt（证据回执）**；环境是否为生产由 `environments.type` 决定（而非环境名）

### 发布后观察窗护航（Post-Deploy Watch Window Guard）

非回滚任务到达 `SUCCESS` 终态后，自动进入发布后观察窗（由控制面 `deploy_guard.py` 巡检，时长受 `cicd.deploy.watch_window_minutes` 控制，默认 `10` 分钟）：

- 观察窗内若监测到目标服务出现**未静默的 P0/P1 告警**，且 `cicd.deploy.watch_auto_approval = true`（默认开启），系统会自动计算本次发布与上一成功版本的 `deploy_release_snapshots` YAML 快照差异，自动创建一张回滚审批单（指向 `POST /cicd/api/deploys/{id}/rollback`）推送至三合一审批中心，由人工一键确认回滚，绝不静默越权执行。

### 发布前快照与内容级差异

`apply` **之前**把渲染出的整份 YAML 存进 `deploy_release_snapshots`（失败任务也有），
`GET /api/deploys/:id/diff` 对比**上一次成功发布**的快照，按 `kind|namespace|name`
给出新增/修改/删除 + 前后全文。

和 `changes`（apply 后从集群读回的实际结果）的区别：后者回答「集群里变成了什么」，
快照差异回答「我们本来要部署什么」——模板少传一个变量、HPA 阈值被顺手改，
只有后者看得出来。基线只取「成功过的那次」：失败任务渲染出来的东西可能没落到集群。

### 发布结果与审批通知（飞书）

任务到达终态（`SUCCESS` / `FAILED` / `CANCELLED`，受 `cicd.notify.on_finish` 开关控制）以及生产审批状态流转（进入 `PENDING_APPROVAL` 待审批、审批通过回到 `PENDING` 入队）时，向飞书群自定义机器人推送 `"msg_type": "text"` 纯文本通知（失败附带原因）。
配置在平台配置中心 `通知` 组（未配置平台项时回退环境变量 `ZEBRA_FEISHU_WEBHOOK` / `ZEBRA_FEISHU_SECRET`）：`cicd.notify.feishu_webhook`（空 = 不推）、
`cicd.notify.on_finish`、`cicd.notify.feishu_secret`（机器人开了「签名校验」时填）。

- 签名算法：`hmac_sha256(key = timestamp + "\n" + secret, msg = "")`，base64
- **飞书签名错/关键词不匹配返回 HTTP 200 + `code:19021`** —— 只看状态码会把「没发出去」当成功，因此发送器会显式解析响应 JSON 中的 `code` / `StatusCode`
- 「平台治理 → 平台配置 → 通知」有 **发送测试消息** 按钮（`POST /api/notify/test`），
  会主动调用 `platformconfig.Invalidate()` 绕过 30 秒配置缓存，保存密钥后立刻测就能读到新值

### 健康检查的判定条件（HTTP Pod Proxy 与 SPDY `exec` 双模式）

支持两种探针模式（默认只探一个 Ready Pod，开启 `AllPods` 则探全部 Ready Pod）：

1. **HTTP 探针（默认）**：经 API Server 的 Pod proxy 发 HTTP `GET`，默认认 `200-299`，以下三种判定条件均可选配（留空保持默认）：

| 字段 | 说明 |
|---|---|
| 期望状态码 | `200` / `200-299` / `200,204` / `200,300-399`；留空 = 200-299 |
| 响应体需包含 | 例如 `/readyz` 返回 `{"status":"ok"}` 时填 `status` |
| 请求头 | 每行 `Key: Value`（也接受 `Key=Value`），用于带鉴权的探针 |

2. **容器内命令探针（`type = "exec"`）**：通过 Kubernetes SPDY 执行器在目标容器内运行指定健康检查命令（适用于无 HTTP 端口的 Worker / 消费进程 / 自定义脚本），退出码为 `0` 判通过，非 `0` 附带 stdout/stderr 片段判失败。

通过/失败都会把判定依据写进任务说明，失败时附实际响应体或命令输出片段。

> HTTP 探针实现上不能用 `ProxyGet`：它把非 2xx 变成 error 并丢掉状态码，判不了「期望 503 = 未就绪」。
> 现在直接打 `RESTClient().Get().AbsPath("/api/v1/namespaces/<ns>/pods/<pod>:<port>/proxy<path>")`。

### 支持 apply 的资源类型

| 客户端 | 资源 |
|---|---|
| typed client（`clientset.CoreV1()`） | `Namespace`（`Create`）/ `ConfigMap`（typed Server-Side Apply）/ `Service`（typed Server-Side Apply） |
| dynamic client（Server-Side Apply） | `Deployment`（经 `prepareDeploymentObject` 注入标签/注解后走 `applyUnstructured`）/ `StatefulSet` / `DaemonSet` / `CronJob` / `Job` / `Ingress` / `HPA` / `Secret` / `PVC` / `ServiceAccount` / `PDB` |

未登记的 kind 会明确报错并列出支持清单——旧实现是「打一行 warn 然后当成功」，
用户以为发上去了，集群里什么都没有。

### 改动记录长什么样

```text
ConfigMap    default/zebra-demo-config   更新   → 修改 LOG_LEVEL；删除 FEATURE_X
Service      default/zebra-demo          更新   type=ClusterIP ports=8000→8000/TCP
Deployment   default/zebra-demo          更新   todo-service:...12950 → ...13228
StatefulSet  default/zebra-demo-cache    已应用
```

### 版本、回滚与取消

| 能力 | 说明 |
|---|---|
| 版本 | 任务记录 `image_tag`；回滚任务带 `rollback_from` 与「回滚」标记 |
| 历史版本 | `GET /api/deploys/:id/versions`：同应用同环境的成功版本时间线，可回滚到任意一条（跳过构建） |
| 一键回滚 | 回到上一个成功版本 |
| 自动回滚 | 部署配置里的开关（默认关）；只在状态真正落 FAILED 时触发一次，回滚任务自身失败不再回滚 |
| 取消 | `POST /api/deploys/:id/cancel`：`CANCELLED` 是终态，worker 在阶段边界与等待循环里读到就退出，取消后不会被 FAILED 覆盖 |

状态机：

```text
PENDING          -> BUILDING | FAILED | CANCELLED
PENDING_APPROVAL -> PENDING (批准入队) | CANCELLED (拒绝或超时自动过期)
BUILDING         -> PUSHING  | FAILED | CANCELLED
PUSHING          -> DEPLOYING| FAILED | BUILDING | CANCELLED
DEPLOYING        -> SUCCESS  | FAILED | BUILDING | CANCELLED
FAILED           -> BUILDING
SUCCESS / CANCELLED -> 终态
```

### 批量发布（串行）

同一环境多个应用**串行**执行，不是并行——并行会把集群同时推向多个滚动更新、出问题也判断不出是哪一步。

- 建批次时整批校验 preflight，任何一条不合格就整批拒绝，不留半个批次
- 全部任务一次落库，只让第 1 条入队；一条到终态才放行下一条
- 失败策略：`stop`（默认，后面的标 CANCELLED 并写明原因）/ `continue`
- `ResumeBatches()` 挂在巡检里：进程重启后补放漏掉的那一条

| 接口 | 用途 |
|---|---|
| `POST /api/deploys/batch` | 建批次（env + 应用列表 + 失败策略） |
| `GET /api/deploys/batch/:batchID` | 批次详情与进度汇总 |
| `POST /api/deploys/batch/:batchID/cancel` | 取消整批 |
| `POST /api/deploys/batch/:batchID/retry` | 重试批次中未成功的任务（支持 `{"from_seq": n}`；已成功的保持不动，仅将失败/取消的任务重新排队） |
| `POST /api/deploys/batch/:batchID/reorder` | 调整批次内队列顺序（只在未开始/等待中生效，已成功的固定队首） |

### 审计

| 记录 | 位置 |
|---|---|
| 任务发起人 | `deploy_tasks.operator`，取网关注入的 `X-User-Name`；回滚记操作人，自动回滚记 `system(auto-rollback)` |
| 部署配置变更 | `application_deployment_histories`：动作 / 操作人 / 摘要 / 改动后快照，`GET /api/application/template/:id/history` |
| 状态迁移 | `deploy_task_events`：每次状态变化的 from/to 与原因 |

### 两个默认关闭的策略开关

| 开关 | 打开后 |
|---|---|
| 健康检查覆盖全部 Pod | 所有 Ready Pod 都要通过（默认只探一个，快） |
| 部署失败自动回滚 | 部署 / Pod 就绪 / 健康检查失败时回滚到上一个成功版本 |

默认关闭是有意的：不同团队对「部署成功」的定义不同，默认行为要保持简单可预期。

### 平台配置（`platform_config`，30 秒热生效）

发布侧的阈值、通知与发布后观察窗策略不在本地配置文件里，统一在平台配置中心 `/settings` 修改（全平台共 35 个热配置键，其中发布相关核心键如下）：

| 配置项 | 默认 | 效果 | 需重启 |
|---|---|---|---|
| `cicd.deploy.max_batch_size` | `20` | 批量发布一次最多几个应用（超限 400 并提示拆批） | 否 |
| `cicd.task.stale_timeout_minutes` | `40` | 多久没动静的任务判为僵死并回收 | 否（每 10 分钟巡检时动态读取） |
| `cicd.approval.timeout_minutes` | `30` | 生产发布审批单有效期（分钟） | 否 |
| `feature.deploy.auto_rollback_default` | `false` | 新建部署配置时「失败自动回滚」的默认值 | 否 |
| `cicd.notify.feishu_webhook` | `""` | 飞书自定义机器人 Webhook 地址（空则回退 `ZEBRA_FEISHU_WEBHOOK`，仍为空则不推送） | 否 |
| `cicd.notify.feishu_secret` | `""` | 飞书机器人签名密钥（空则回退 `ZEBRA_FEISHU_SECRET`） | 否 |
| `cicd.notify.on_finish` | `true` | 任务到达终态（`SUCCESS` / `FAILED` / `CANCELLED`）时是否发送飞书通知 | 否 |
| `cicd.deploy.watch_window_minutes` | `10` | 发布成功后观察窗时长（分钟，供控制面 `deploy_guard.py` 监控新发服务告警） | 否 |
| `cicd.deploy.watch_auto_approval` | `true` | 观察窗内命中未静默 P0/P1 告警时是否自动生成回滚审批单 | 否 |

读取实现：`internal/platformconfig/config.go`（默认 `30s` TTL 缓存，可通过 `ZEBRA_CONFIG_TTL_SECONDS` 调整；任何异常回落默认值，不阻塞发布）。
注意代码中默认拉取地址为 `http://127.0.0.1:4125/internal/settings/effective`：**在容器内运行时必须显式注入 `ZEBRA_SETTINGS_URL=http://host.docker.internal:4125/internal/settings/effective` 以及 `ZEBRA_INTERNAL_TOKEN`**
——**未注入时不会报错，只会永远静默使用代码默认值**，这是排查「改了配置没生效」时第一个该看的地方。

两条边界：

- `auto_rollback_default` **只作用于新建**的部署配置；用它改历史配置等于让一批老应用突然开始自动回滚，风险太大。
- `AutoRollbackOnFailure` 在 API 里是 `bool`，分不出「没传」与「显式关」，所以「没传才套默认值」需要改成 `*bool`（会动前后端契约），暂未做。

### 项目级权限

应用与发布任务都受项目授权约束（角色绑定 `role_repos` 与 RBAC 用户级单独授权 `user_grants[repo]` **求并集** `role_repos ∪ user_grants[repo]`，经网关 `X-Allowed-Repos` 注入）：能看见的项目才看得见应用，能看见应用才能发。
回滚同样要过守卫 —— 早期 `rollback` handler 漏了这道检查，受限账号能给别人的任务建回滚（已修并补测试）。

## 🗄️ 代码仓库服务（配置管理 → 代码仓库）

这里管的是**站点**，不是某个仓库：一个 GitLab/GitHub 站点配一次地址和令牌，
站下的几十个仓库共用这份凭据。「项目管理 → 项目列表」管的是具体仓库。

| 字段 | 说明 |
|---|---|
| 形态 | `本地`（自建/内网，常见自签证书）/ `云上`（公网 SaaS） |
| 平台 | GitLab / GitHub / Gitee / Gitea / 其它兼容 HTTP 接口 |
| API 地址 | 本地填站点根地址（`https://gitlab.example.com`，不用带 `/api/v4`）；GitHub/Gitee 留空按官方地址补 |
| 访问令牌 | **只写不读**：列表只返回 `has_token`，编辑时留空表示不修改 |
| 跳过证书校验 | 自建站点自签证书时打开；云上不要开 |

### 代码仓库管理接口一览

| 接口 | 用途 |
|---|---|
| `GET` / `POST /api/git-servers` | 站点列表（访问令牌脱敏为 `has_token`）/ 新增站点 |
| `PUT` / `DELETE /api/git-servers/:id` | 更新（令牌留空则保持不变）/ 删除站点 |
| `POST /api/git-servers/test` | 用**表单当前填写的值**测试连通性（无需先保存） |
| `POST /api/git-servers/:id/test` | 测试已保存站点的连通性，并把测试时间/结果/原因写回该行 |
| `GET /api/git-servers/:id/projects?search=&page=&size=` | 分页浏览站点可见项目（服务端分页，带 `imported` 标记；`total` 返回当前页实际条数） |
| `POST /api/git-servers/:id/import-repos` | 仅导入勾选的项目（请求体 `{"project_paths": ["owner/repo", ...]}`，跨 GitLab/GitHub/Gitee/Gitea 统一按完整路径认领） |
| `POST /api/git-servers/:id/sync-repos` | 幂等同步当前令牌可见的全部非归档项目 |
| `GET /api/git-servers/:id/project?path=<owner/repo>` | 按项目完整路径查询单个项目详情（新建仓库时自动回填字段） |
| `GET /api/git-servers/:id/refs?path=<owner/repo>&kind=branch\|tag&search=` | 按项目完整路径拉取分支或标签列表（支持关键字过滤） |

### 连通性测试

`POST /api/git-servers/:id/test` 用库里已保存的配置打一次各平台的「当前用户」接口，
结果（时间 / 是否通过 / 原因）写回该行，列表上直接能看到「上次什么时候测的、为什么失败」。

| 平台 | 探测接口 |
|---|---|
| GitLab | `{api}/api/v4/user` + `PRIVATE-TOKEN` |
| GitHub | `{api}/user` + `Authorization: Bearer` |
| Gitee | `{api}/user?access_token=…` |
| Gitea | `{api}/api/v1/user` + `Authorization: token` |

失败原因会翻成人话：域名解析失败 / 连接被拒 / 请求超时（8s）/ TLS 证书校验失败（提示打开跳过校验）/ 401 认证失败。
表单里还有一个「测试连接」（`POST /api/git-servers/test`），用**当前填的值**先测一次，不必先保存。

### 同步项目到「项目列表」

`POST /api/git-servers/:id/sync-repos` 把站点下当前令牌可见的项目拉进「项目管理 → 项目列表」：

- 按「站点内项目 ID」认领（`repos.external_id`）→ **幂等**，重复点不会重复建
- 归档项目跳过并在结果里说明
- 老记录（没有 external_id）按仓库地址认领，地址先归一化（去 `.git`、去末尾斜杠、转小写）
- 同名项目（不同 group）用 `path_with_namespace` 兜底，避免撞 `c_name` 唯一索引让整批失败

页面上是「代码仓库」行内的**同步仓库**按钮，弹窗给出「拉取 / 新增 / 更新 / 跳过」四个数。

也可以在「项目管理」里按项目挑：`GET /api/git-servers/:id/projects?search=&page=&size=10`
（服务端分页 + 搜索，带 `imported` 标记，`total` 为当前页返回条数）→ `POST /api/git-servers/:id/import-repos`（请求体 `{"project_paths": ["owner/repo", ...]}`）只导入勾选的。

### 构建任务的 Git 引用从哪来

`GET /api/deploys/git-refs?application_id=&env_id=`：应用 → 仓库 → 仓库所属**代码仓库站点** → 拉分支或标签。
用分支还是标签，取部署配置里的 `build_source`，用户不用自己判断。
仓库没关联站点时直接返回可读错误（"请先在项目管理里从代码仓库导入或同步一次"），前端退回手填。


> 注意：测试是从 **CICD 服务所在网络**发起的。如果 CICD 跑在容器里，`127.0.0.1` 指的是容器自己，
> 要填宿主或站点的真实地址（容器内访问宿主可用 `host.docker.internal`）。

## ☸️ 集群与节点运维能力

### 工作负载工作台

| 接口 | 说明 |
|---|---|
| `GET /api/k8s/clusters/:id/namespaces` | 命名空间列表（前端搜索下拉用） |
| `GET /api/k8s/clusters/:id/workloads` | 按 Deployment/StatefulSet/DaemonSet 汇总就绪副本、异常摘要、CPU/内存 |
| `GET /api/k8s/clusters/:id/workloads/:kind/:name/pods` | Pod 列表，支持 `keyword`（Pod 名或 IP）**服务端过滤** + `page`/`size` 分页，返回 `{total, records}` |
| `POST /api/k8s/clusters/:id/workloads/:kind/:name/restart` · `/scale` | 重启工作负载（`types.StrategicMergePatchType`）· 扩缩容副本数 |
| `GET` / `PUT /api/k8s/clusters/:id/workloads/:kind/:name/resources` | 查看 / 调整容器 CPU 与内存 requests & limits |

指标来自 `metrics.k8s.io`，**采集不到时返回 null 而不是 0**——0% 会被误读成“服务空闲”。
集群需装 metrics-server（kind 环境要打 `--kubelet-insecure-tls`）。

### Pod 日志 / 事件 / 终端 / 文件

| 接口 | 说明 |
|---|---|
| `GET .../pods/:pod/logs` | 支持 `previous`（上一次容器）、`tail`、`since`；`since>0` 时只返回增量并忽略 `tail` |
| `GET .../pods/:pod/events` | Pod 相关事件 |
| `GET .../pods/:pod/terminal` | **WebSocket**，SPDY + TTY，优先 bash 退 sh，支持 resize |
| `GET .../pods/:pod/download?path=` | 打 `application/x-tar`，目录也能打包 |
| `POST .../pods/:pod/upload` | multipart，单文件上限 50MB |
| `POST .../pods/:pod/exec` | 非交互式单次命令执行 |

### 诊断上下文包

`GET /api/k8s/clusters/:id/diagnose-context?namespace=&workload=&kind=&pod=` 由服务端一次组装现场快照，返回结构为：
`{source, cluster_id, namespace, workload, pods, total_pods, problem_pods, events, log_tail, log_previous, log_truncated, summary}`（针对单个目标异常/指定 Pod 抓取最近 200 行且上限 8 KB 的当前日志 `log_tail` 与前次崩溃容器日志 `log_previous`，超出时标记 `log_truncated: true`）。

**Pod 选取规则**：先取全量（上限 1000）再按健康度分组——未就绪 / 有重启 / 容器非 running / 有过退出码
算异常，异常的全给（最多 10 个）、正常的补 2 个作对照，最多 12 条进 `pods` 上下文；
`summary` 里写明总 Pod 数 `total_pods` 与异常数 `problem_pods`。
这样几十上百 Pod 的服务不会因为“按页截断”把真正出问题的挡在外面。

### 节点 SSH 与容器操作

| 接口 | 说明 |
|---|---|
| `GET /api/linux-machines/:id/terminal` | WebSocket，Go `x/crypto/ssh` → sshd，必须先 `RequestPty` 否则 `Shell()` 失败 |
| `GET /api/linux-machines/:id/containers/:cid/logs` | `since` 秒级增量（前端按最大重叠行去重） |
| `GET /api/linux-machines/:id/containers/:cid/terminal` | `docker exec -it` 进容器 |
| `GET/POST /api/linux-machines/:id/download`、`.../upload` | 节点与容器内文件传输（容器走 `docker exec` 打 tar） |
| `POST /api/linux-machines/batch-command` | 多主机批量执行命令（**强制两步确认**：先传 `dry_run: true` 校验目标主机与命令并签发 5 分钟有效、单次消费的 `confirm_token`，再带 `confirm_token` 真正执行） |

> **WebSocket 空闲超时提示**：边缘 Nginx 或反向代理需调大 WebSocket 空闲读写超时（如 `proxy_read_timeout 3600s;` / `proxy_send_timeout 3600s;`），否则默认 60 秒无输入时终端长连接会被代理层断开。

## 🛠️ 技术栈

| 类别         | 组件                                          |
| ------------ | --------------------------------------------- |
| 后端框架     | Go 1.25 + Gin                                 |
| 数据库       | PostgreSQL 16 + GORM v2                       |
| 任务队列     | Redis + Asynq（hibiken/asynq）                |
| 配置管理     | Viper（YAML 文件 + 环境变量）+ Nacos（可选）  |
| 日志与指标   | Zap + Lumberjack、Prometheus `client_golang`  |
| 外部集成     | GitLab API、Jenkins API、Harbor API、K8s SDK  |
| 实时通信     | WebSocket（gorilla/websocket）                |
| API 文档     | Swaggo + Swagger UI                           |

## 🧭 在 ZebraOps 中的位置

发布与执行中枢：连着 GitLab（代码）、Jenkins（流水线）、Harbor/Registry（镜像）、Kubernetes（运行时）、Linux 机器（部署目标）。

**AI 层的接入方式**：小马通过 MCP 调用本服务的 REST 接口完成「看一眼 / 改一下」。全平台目录共 **67 个契约工具 / 338 个动作**（运行时总计 **72 个 MCP 工具**），其中 `cicd` 服务占 **32 个契约工具 / 164 个动作**（覆盖 177 条路由）。每个写操作都套了三道闸：

1. **dry-run**：先算一遍影响，不落库。
2. **人工审批**：审批单进三合一审批中心（`agent_approval` / `deploy_approvals`），人批准后才执行。
3. **Verify + 回滚**：执行后回查真实状态，`rollback_rules.yaml` 白名单字段支持撤回。

全平台 **179 个非只读动作**（`write 131 / destructive 48`）中，生成器基线验证规则共 **149 条**：**strong 112**（断言具体字段值）/ **medium 15**（用返回 `id` 回查）/ **weak 22**（只证明接口返回 2xx，受 `test_weak_rules_bounded_at_25` 硬上限 `<= 25` 守护）；另有 **30 个明确标为不可验证**（`149 + 30 = 179`，如 `cicd_servers.exec`、`cicd_k8s_cluster.connect`、`cicd_linux_machines.connect` 等，结果只存在于目标机或一次性通道上），未覆盖 **0**；运行时叠加手写与自动规则合并去重后共 **154 条**有效规则。

---

## 🌳 目录结构

```text
ZebraCICD/
├── cmd/
│   └── migrate-creds/    # 存量明文凭据迁移为 enc:v1: 密文的命令行工具
├── config/               # 配置加载（Viper）
│   ├── config.go         #   Config 结构体定义与环境变量映射
│   └── configs.yaml      #   本地默认配置
├── docs/                 # 本地文档（configuration/errors/schema.md）与 Swagger 生成产物
├── internal/
│   ├── api/              # Gin 路由注册 & 请求绑定
│   ├── core/             # 外部系统客户端（GitLab / Jenkins / Harbor / K8s）
│   ├── fieldcrypt/       # 凭据列字段级加密（AES-256-GCM）
│   ├── handler/          # GORM 数据库 CRUD
│   ├── model/            # 数据模型（GORM + JSON，含 credential_hooks.go）
│   ├── platformconfig/   # 平台热配置客户端（30s TTL 缓存，异常回落默认值）
│   ├── service/          # 业务编排（构建、部署、应用、集群与主机运维等）
│   │   ├── deployService.go       # 主流水线：构建→推送→apply→就绪→健康检查
│   │   ├── deployPreflight.go     # 应用×环境 → 发布参数解析与阻断项
│   │   ├── deploy_health.go       # 就绪等待 + 快速失败
│   │   ├── deploy_health_spec.go  # 期望状态码/响应体/请求头判定 + Pod proxy 请求
│   │   ├── deploy_changes.go      # YAML→JSON 安全转换 + 资源改动对比
│   │   ├── deploy_snapshots.go    # 发布前渲染快照持久化与内容级 diff
│   │   ├── deploy_apply_extra.go  # dynamic client apply（StatefulSet/CronJob/Ingress…）
│   │   ├── deploy_preview.go      # 发布前 dry-run 预览
│   │   ├── deploy_autorollback.go # 失败自动回滚的三条件判定
│   │   ├── deploy_batch.go        # 批量发布：批次创建/串行推进/重启补放
│   │   ├── deploy_batch_ops.go    # 批量发布：从序号重试与未完成项重排
│   │   ├── deploy_approvals.go    # 生产发布审批闸门与超时回收
│   │   ├── deploy_cancel.go       # 取消任务 + 版本时间线
│   │   ├── notifier.go            # 飞书自定义机器人结果通知与签名
│   │   ├── gitServer*.go          # 代码仓库站点管理、连通性探测、同步与导入
│   │   ├── k8sWorkload.go         # 工作负载总览、Pod 检索与诊断上下文包
│   │   └── deployment_history.go  # 部署配置变更审计
│   ├── types/            # 公共类型与统一响应结构
│   └── worker/           # Asynq Worker（异步部署任务处理）
├── pkg/
│   ├── log/              # Zap 日志初始化封装
│   ├── middleware/       # 请求日志（requestLogger.go）与 Prometheus 指标（metrics.go）中间件
│   ├── nacos/            # Nacos 客户端 & 配置加载器
│   ├── queue/            # Asynq Client / Server 封装
│   ├── ssh/              # SSH 客户端（Linux 主机操作）
│   └── timeutil/         # 时间工具（JSON 序列化格式）
├── scripts/              # 辅助脚本（run.sh）
├── Dockerfile            # 容器镜像构建文件
├── start.sh              # 带 Nacos 默认环境变量的启动脚本
├── main.go               # 服务入口
├── LICENSE / NOTICE      # Apache-2.0 协议与署名
└── go.mod
```

## ⚡ 快速开始

### 前置依赖

- Go 1.25+
- PostgreSQL 16（服务启动时 `main.go` 执行核心模型 `AutoMigrate`，另有 5 张业务演进表 `deploy_approvals`、`deploy_release_snapshots`、`deploy_operations`、`k8s_object_versions`、`param_template_histories` 由 `internal/service` 各模块初始化时按需 `AutoMigrate`）
- Redis（Asynq 任务队列，默认 `127.0.0.1:6379`）

### 配置

核心配置可通过 `config/configs.yaml` 或 `ZEBRA_` 前缀环境变量覆盖，另有运行时环境变量控制热配置拉取、滚动超时、集群拉取镜像地址替换与飞书兜底通知：

| 配置项（YAML 路径）         | 环境变量                   | 说明                                                     | 默认值（`config.go` / `configs.yaml`） |
| --------------------------- | -------------------------- | -------------------------------------------------------- | -------------------------------------- |
| `app.Port`                  | `ZEBRA_APP_PORT`           | 服务监听端口（绑定 `0.0.0.0:<Port>`）                    | `4123`                                 |
| `app.DatabaseURL`           | `ZEBRA_APP_DATABASEURL`    | PostgreSQL 连接串（必填）                                | —                                      |
| `app.RBACURL`               | `ZEBRA_APP_RBACURL`        | 高危动作（终端/上传下载/批量命令）事前校验调用的 RBAC 地址；**Linux 宿主机裸跑时请覆盖为 `http://127.0.0.1:4122`** | `http://host.docker.internal:4122` |
| `app.GitLabURL`             | `ZEBRA_APP_GITLABURL`      | 默认 GitLab 地址                                         | `https://gitlab.com`（YAML 示例 `https://gitlab.example.com`） |
| `app.GitLabToken`           | `ZEBRA_APP_GITLABTOKEN`    | GitLab Private Token                                     | —                                      |
| `app.HarborURL`             | `ZEBRA_APP_HARBORURL`      | Harbor / 镜像仓库地址                                    | `registry.cn-shanghai.aliyuncs.com`    |
| `app.HarborUser`            | `ZEBRA_APP_HARBORUSER`     | Harbor 用户名（匿名 `registry:2` 留空即可）              | —                                      |
| `app.HarborPassword`        | `ZEBRA_APP_HARBORPASSWORD` | Harbor 密码                                              | —                                      |
| `app.JenkinsURL`            | `ZEBRA_APP_JENKINSURL`     | Jenkins 地址                                             | `http://127.0.0.1:8080/`（YAML 默认）  |
| `app.JenkinsUser`           | `ZEBRA_APP_JENKINSUSER`    | Jenkins 用户名                                           | `jenkins`（YAML 默认）                 |
| `app.JenkinsPass`           | `ZEBRA_APP_JENKINSPASS`    | Jenkins 密码 / API Token                                 | —                                      |
| `redis.addr`                | `ZEBRA_REDIS_ADDR`         | Redis 地址                                               | `127.0.0.1:6379`                       |
| `redis.password`            | `ZEBRA_REDIS_PASSWORD`     | Redis 密码                                               | —                                      |
| `redis.db`                  | `ZEBRA_REDIS_DB`           | Redis DB 编号                                            | `0`                                    |
| `worker.concurrency`        | `ZEBRA_WORKER_CONCURRENCY` | Asynq Worker 并发数                                      | `3`                                    |
| —（运行时环境变量）         | `ZEBRA_SETTINGS_URL`       | 平台热配置接口地址；**容器内必须显式设为 `http://host.docker.internal:4125/internal/settings/effective`** | `http://127.0.0.1:4125/internal/settings/effective` |
| —（运行时环境变量）         | `ZEBRA_CONFIG_TTL_SECONDS` | `platform_config` 本地缓存 TTL（秒）                     | `30`                                   |
| —（运行时环境变量）         | `ZEBRA_DEPLOY_ROLLOUT_TIMEOUT_SECONDS` | K8s 工作负载滚动就绪等待超时（秒）           | `180`                                  |
| —（运行时环境变量）         | `ZEBRA_REGISTRY_PULL`      | K8s 节点侧拉取镜像使用的 Registry 地址覆盖（解决容器/宿主机/kind 节点视角不一致） | — |
| —（运行时环境变量）         | `ZEBRA_FEISHU_WEBHOOK` / `ZEBRA_FEISHU_SECRET` | 平台配置中心未填写飞书 Webhook / 签名密钥时的环境变量兜底值 | — |

### 运行

```sh
# 1. 下载依赖
go mod tidy

# 2. 修改 config/configs.yaml 或导出环境变量（如 ZEBRA_APP_DATABASEURL、裸机下 ZEBRA_APP_RBACURL=http://127.0.0.1:4122）
# 3. 直接启动服务（默认不连接 Nacos，仅使用本地 YAML 与环境变量）
go run main.go

# 或使用启动脚本（注意：./start.sh 会默认导出 NACOS_SERVER_ADDR=localhost:8848 等 Nacos 变量）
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

### 凭据列字段级加密密钥（`ZEBRA_FIELD_KEY`）

落库的外部凭据列（K8s Token/CA/客户端证书与私钥、Git Token、镜像仓库口令、SSH 密码/私钥、云厂商 SecretKey）由 GORM `BeforeSave` Hook 自动做 `AES-256-GCM` 加密，密钥优先级如下：

1. `ZEBRA_FIELD_KEY` —— 32 字节密钥（支持 hex 或 base64 编码，**推荐**）
2. `ZEBRA_SECRET_KEY` —— 对该字符串取 SHA-256 派生 32 字节密钥
3. **两者均未配置 → 明文模式**：启动时打印 `WARN` 日志，不阻断本地开发启动

已加密的值带 `enc:v1:` 前缀；不带前缀的历史明文数据读取时原样透传，更新保存时逐行自动重加密（也可用 `go run ./cmd/migrate-creds` 批量迁移）。**注意**：`ZEBRA_FIELD_KEY` 一旦启用必须保持稳定，更换密钥会导致历史密文无法解密。

## 🔧 Nacos 配置中心（可选）

配置 Nacos 后，服务启动时将从 Nacos 拉取数据库连接串、GitLab Token 等敏感配置，覆盖本地 `configs.yaml`（`config.go` 同时兼容 `ZEBRA_NACOS_*` 与裸 `NACOS_*` 环境变量）：

```sh
export ZEBRA_NACOS_SERVER_ADDR="localhost:8848"   # 或 NACOS_SERVER_ADDR
export ZEBRA_NACOS_NAMESPACE="zebra-dev"          # 留空则使用 public 命名空间
export ZEBRA_NACOS_USERNAME="nacos"
export ZEBRA_NACOS_PASSWORD="nacos"
export ZEBRA_NACOS_GROUP="DEFAULT_GROUP"
```

直接执行 `go run main.go` 且未设置 `ZEBRA_NACOS_SERVER_ADDR` / `NACOS_SERVER_ADDR` 时，Nacos 集成自动跳过；注意 `./start.sh` 默认导出了 `localhost:8848`，无 Nacos 环境请直接运行 `go run main.go` 或编译后的二进制。

## ☸️ 对接 Kubernetes 集群

通过前端或 API 将集群的 `apiServer`、`token`、`CA 证书` 录入系统，部署时自动获取客户端。

首次接入集群，需创建专用 ServiceAccount 并授予覆盖部署资源、工作负载扩缩容、Pod 日志/终端/探针代理及指标采集的 `ClusterRole`：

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
    resources:
      - nodes
      - pods
      - services
      - namespaces
      - configmaps
      - secrets
      - events
      - persistentvolumeclaims
      - serviceaccounts
    verbs: ["create", "get", "list", "watch", "update", "patch", "delete"]
  - apiGroups: [""]
    resources: ["pods/log", "pods/exec", "pods/proxy"]
    verbs: ["create", "get", "list", "watch"]
  - apiGroups: ["apps"]
    resources:
      - deployments
      - statefulsets
      - daemonsets
      - replicasets
      - deployments/scale
      - statefulsets/scale
    verbs: ["create", "get", "list", "watch", "update", "patch", "delete"]
  - apiGroups: ["batch"]
    resources: ["jobs", "cronjobs"]
    verbs: ["create", "get", "list", "watch", "update", "patch", "delete"]
  - apiGroups: ["networking.k8s.io"]
    resources: ["ingresses"]
    verbs: ["create", "get", "list", "watch", "update", "patch", "delete"]
  - apiGroups: ["autoscaling"]
    resources: ["horizontalpodautoscalers"]
    verbs: ["create", "get", "list", "watch", "update", "patch", "delete"]
  - apiGroups: ["policy"]
    resources: ["poddisruptionbudgets"]
    verbs: ["create", "get", "list", "watch", "update", "patch", "delete"]
  - apiGroups: ["metrics.k8s.io"]
    resources: ["pods", "nodes"]
    verbs: ["get", "list"]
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

## 📈 可观测性（Prometheus 指标）

`GET /metrics` 暴露 Prometheus 文本格式指标。**注意：`ZebraCICD` 监听 `0.0.0.0:4123`（而非 `127.0.0.1`），`/metrics` 未经过 `ZebraGateway` 代理且代码内无鉴权**，部署时务必保持 `4123` 端口仅内网可达（不要直接暴露到公网），仅供内网监控栈抓取：

- `zebra_cicd_http_requests_total{method,route,status}` / `zebra_cicd_http_request_duration_seconds{method,route}` —— `route` 为路由模板
- `zebra_cicd_deploy_tasks_total{status,env_id}` —— 发布任务终态数（发布是异步的，失败率只能从这里算）
- `zebra_cicd_deploy_task_duration_seconds{status}` —— 发布任务端到端耗时

**写操作错误码**：`record not found` → 404、唯一索引冲突（重名）→ 409、外键违约/非法参数 → 400，
其余才是 500。调用方犯的错不能记到平台头上——网关 5xx 比例和 SLO 燃烧告警都看这个数。

## 🤝 贡献指南

欢迎提交 Pull Request，请确保：

- 代码通过 `go fmt` 格式化
- 新增 API 已更新 Swagger 注释并执行 `swag init`
- 关键业务逻辑有单元测试覆盖

如有问题请在 [Issues](https://github.com/ZebraOps/zebra-cicd/issues) 提交。

## 💬 联系方式

- 邮箱：iamnumachen@gmail.com
- GitHub Issue：[提交问题](https://github.com/ZebraOps/zebra-cicd/issues/new)

## 📄 License

[Apache-2.0](./LICENSE)，署名见 [NOTICE](./NOTICE)。

## 🧪 测试与质量现状

- **Go 单元测试 175 个测试函数 / 50 个测试文件 / 9 个包**，`go test ./...` 全绿；`go build ./...` 必须通过（`GOTMPDIR` 指向本地临时目录，Windows 下偶发权限问题）。
  发布链路的行为都有守护用例：状态机迁移、就绪等待与快速失败、健康检查判定、自动回滚三条件、YAML→JSON 类型收敛、变更历史不建外键（否则删不掉配置）、批次串行与失败即停。
- 写操作验证规则有守护测试：[zebra-agent](https://github.com/ZebraOps/zebra-agent) 中的 `tests/test_verify_coverage.py`（每条写操作必须有规则或明确标注不可验证）。
- 真实链路验证：kind 集群（context `kind-zebra`）上做过删 Pod、Deployment 滚动重启、改应用（`/readyz` → `/healthz`）等端到端演练，含审批与回滚。

## ⚠️ 已知限制

- **凭据仅在配置密钥时加密**：未设置 `ZEBRA_FIELD_KEY` / `ZEBRA_SECRET_KEY` 时服务以明文模式启动（仅打 `WARN` 日志）；历史明文行需更新写入或执行 `cmd/migrate-creds` 才会重加密；且 GORM `Updates(map[string]any{...})` 会绕过模型 Hook，写凭据必须用结构体形式。
- **文件下载整包缓冲在内存中**：`DownloadTar` / `DownloadPath` 将完整 `[]byte` 读入内存后写出（上传限制单文件 50 MB，但下载尚未流式化），下载超大目录可能耗尽进程内存。
- **多副本选主未实现**：僵死任务回收与批次补放 ticker 默认按单实例运行假设设计，多副本同时运行可能重复推进同一批次的下一条任务。
- **30 个非只读动作明确不可验证**（`exec` / `connect` / 一次性触发类），结果只在目标机或外部系统，需人工确认。
- **生成器基线 149 条验证规则中含 22 条 weak 验证**（`strong 112 / medium 15 / weak 22`，由 `test_weak_rules_bounded_at_25` 硬锁 `<= 25` 上限；运行时合并手写规则后共 **154 条**有效规则）：weak 规则仅证明「接口返回 2xx」，仍在持续向具体字段断言收敛。
- **Jenkins 集成强依赖网络可达**，超时/凭据错误都表现为笼统的 500（具体原因仅在服务端日志）。
- **同应用同环境的发布已互斥**（应用层预检查 + 部分唯一索引），但**不同应用同时改同一份共享 ConfigMap 仍会互相覆盖**。
- **批次仅对未完成项支持重排与重试**：`POST /api/deploys/batch/:batchID/reorder` 与 `/retry` 只处理未成功任务，已成功任务固定在队首。
- **健康检查的请求头只能写静态值**：不支持引用集群 Secret，带鉴权的探针需要把 token 写进应用配置。
- **工作负载指标依赖 metrics-server**：集群未安装时控制台按设计显示 `null`（而非 `0`）。

---

## 🔐 凭据与配置

本仓库**不含任何真实凭据**：

- 配置文件（`config/configs.yaml`）中的 `DatabaseURL`、`JenkinsPass`、`GitLabToken`、`redis.password` 等敏感字段已清空，统一通过 `ZEBRA_` 前缀环境变量（或容器编排环境的 Compose `.env`）注入。
- 落库的外部凭据列（K8s Token/CA、Git Token、镜像仓库口令、SSH 密码/私钥）在配置了 `ZEBRA_FIELD_KEY` / `ZEBRA_SECRET_KEY` 时由 GORM Hook 自动做 `AES-256-GCM` 字段级加密。

| 变量 | 用途 |
|---|---|
| `ZEBRA_APP_DATABASEURL` | PostgreSQL 16 连接串（`zebra_cicd` 库） |
| `ZEBRA_APP_RBACURL` | ZebraRBAC 地址（默认 `http://host.docker.internal:4122`；裸机 Linux 请设为 `http://127.0.0.1:4122`） |
| `ZEBRA_APP_JENKINSPASS`、`ZEBRA_APP_GITLABTOKEN`、`ZEBRA_APP_HARBORUSER`、`ZEBRA_APP_HARBORPASSWORD` | 外部构建与制品系统凭据 |
| `ZEBRA_FIELD_KEY` / `ZEBRA_SECRET_KEY` | 数据库凭据列加密密钥（建议固定 32 字节 `ZEBRA_FIELD_KEY`） |
| `ZEBRA_INTERNAL_TOKEN` | 向控制面拉取 `platform_config` 热配置的内部令牌（未设置时静默回退默认值） |
| `ZEBRA_SETTINGS_URL` / `ZEBRA_CONFIG_TTL_SECONDS` | 平台热配置接口地址（默认 `http://127.0.0.1:4125/internal/settings/effective`，容器内须覆写为 `http://host.docker.internal:4125/internal/settings/effective`）与缓存 TTL（默认 `30` 秒） |
| `ZEBRA_DEPLOY_ROLLOUT_TIMEOUT_SECONDS` / `ZEBRA_REGISTRY_PULL` | 部署滚动等待超时（默认 `180` 秒）与 K8s 节点拉取镜像 Registry 地址改写 |
| `ZEBRA_FEISHU_WEBHOOK` / `ZEBRA_FEISHU_SECRET` | 飞书机器人 Webhook 与签名密钥的环境变量兜底配置 |

## 🔗 相关仓库

全平台共 11 个公开仓库，以 Apache-2.0 协议托管在 GitHub [`ZebraOps`](https://github.com/ZebraOps) 组织：

| 仓库 | 角色 |
|---|---|
| [zebraops](https://github.com/ZebraOps/zebraops) | 项目门面 + 平台总文档 + 同步演示栈 |
| [zebra-demo](https://github.com/ZebraOps/zebra-demo) | 一键演示栈源仓（13 容器编排 / 种子 / 13 段验收） |
| [zebra-admin](https://github.com/ZebraOps/zebra-admin) | 前端管理控制台 |
| [zebra-gateway](https://github.com/ZebraOps/zebra-gateway) | API 网关（鉴权 + 反代） |
| [zebra-rbac](https://github.com/ZebraOps/zebra-rbac) | 身份与权限中心 |
| [zebra-cicd](https://github.com/ZebraOps/zebra-cicd) | 发布 / K8s 执行中枢（本仓库） |
| [zebra-rag](https://github.com/ZebraOps/zebra-rag) | 知识库与检索 |
| [zebra-agent](https://github.com/ZebraOps/zebra-agent) | AI 层：MCP 工具面 + 小马助手 |
| [zebra-alert](https://github.com/ZebraOps/zebra-alert) | 告警接入与响应 |
| [zebra-job](https://github.com/ZebraOps/zebra-job) | 调度与编排 |
| [zebra-web](https://github.com/ZebraOps/zebra-web) | 对外官网与系统文档 |

## 📚 文档

- 本仓库参考文档：[docs/configuration.md](./docs/configuration.md)（配置项）、[docs/errors.md](./docs/errors.md)（错误码）、[docs/schema.md](./docs/schema.md)（表结构）
- 平台架构、AI Native 设计、运维手册、路线图：[ZebraAgent/docs](https://github.com/ZebraOps/zebra-agent/tree/main/docs)（ARCHITECTURE / AI-NATIVE / OPERATIONS / ROADMAP）
- 项目门面与一键演示栈：[zebraops](https://github.com/ZebraOps/zebraops)
