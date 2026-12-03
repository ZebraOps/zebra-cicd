<div align="center">
  <h1>Zebra-CICD</h1>
  <span><a href="./README.md">中文</a> | English</span>
</div>

> Part of [ZebraOps](https://github.com/ZebraOps/zebraops) — the platform's release and Kubernetes execution hub.

<!-- zebra-platform-map: identical in all 10 repos; change one, change them all -->
> **One service of the ZebraOps platform.** Website <https://web.zops.org.cn> · Docs <https://web.zops.org.cn/docs.html> · One-command full demo: [ZebraDemo](https://gitlab.com/zebra-ops/zebraops)

| Service | Responsibility | Port |
| --- | --- | --- |
| [ZebraGateway](https://gitlab.com/zebra-ops/zebra-gateway) | Single entry: JWT auth, dynamic routes, allowlist, access log | 4121 |
| [ZebraRBAC](https://gitlab.com/zebra-ops/zebra-rbac) | Users, departments, roles, permission points, menu tree | 4122 |
| [**ZebraCICD**](https://gitlab.com/zebra-ops/zebra-cicd) | Applications, builds, releases, K8s clusters and hosts | 4123 |
| [ZebraRAG](https://gitlab.com/zebra-ops/zebra-rag) | Knowledge base, chunking, retrieval, evaluation | 4124 |
| [ZebraAgent](https://gitlab.com/zebra-ops/zebra-agent) | Agent, MCP tool surface, XiaoMa assistant | 4125 |
| [ZebraAlert](https://gitlab.com/zebra-ops/zebraalert) | Alert ingest, normalize, noise control, on-call, incidents | 4127 |
| [ZebraJob](https://gitlab.com/zebra-ops/zebrajob) | Scheduler kernel, multi-step orchestration, approvals, retries | 4128 |
| [ZebraAdmin](https://gitlab.com/zebra-ops/zebra-admin) | Web console (React, the only frontend) | 4120 |
| [ZebraWeb](https://gitlab.com/zebra-ops/zebraweb) | Website (static single page, bilingual) | 5173 |
| [ZebraDemo](https://gitlab.com/zebra-ops/zebraops) | Demo stack orchestration + project overview | 8080 |

## 📖 Project Introduction

Zebra-CICD is the CI/CD management service of the ZebraOps cloud-native operations platform, built with Go 1.25 + Gin. It provides unified management of code repositories, build templates, image registries, deployment templates, environments, and Kubernetes clusters. The full pipeline — GitLab code fetch → Jenkins build trigger → Harbor image push → Kubernetes rolling deploy — is orchestrated as an async task queue (Redis + Asynq), with real-time build log streaming via WebSocket.

## ✨ Key Features

- **Multi-resource Management**: Code repos, applications, build/deployment templates, cloud providers, image registries, environments, K8s clusters, and Linux hosts — all in one place
- **End-to-End Deployment**: GitLab → Jenkins → Harbor → Kubernetes rolling release
- **Async Task Queue**: Redis + Asynq. Deploy tasks are **not retried automatically** (`MaxRetry(0)`) — a retry would rebuild, flip statuses back and forth and re-trigger auto-rollback. Failure is terminal; handle it by redeploy or rollback
- **Application × environment driven**: Jenkins job / templates / image / cluster / namespace all come from the deployment config; missing items block the request before anything runs
- **Ready means actually ready**: wait for rollout, then probe the app itself through the Pod proxy (expected status / body substring / headers configurable)
- **Tag for humans, digest for proof**: the manifest is rendered with `repo:tag` (you can see which build it is), while the resolved manifest digest is recorded on the task and in Pod annotations (`zebraops.io/image-tag` / `image-digest` / `deployed-at` / `deploy-task`)
- **Rollback & cancel**: version timeline with rollback to any historical version; in-flight tasks can be cancelled
- **Batch deploy**: multiple applications to one environment, executed **serially**, stop-on-failure or continue; the batch can be reordered and retried from the failed item
- **Production approval gate**: tasks targeting an environment with `type=prod` are created as `PENDING_APPROVAL` and are not queued until a second operator approves (self-approval is rejected; the request expires)
- **Code repository (git server) registry**: register GitLab/GitHub/Gitee/Gitea/other HTTP sites once, test connectivity, then sync or import their projects into the project list
- **Cluster & node operations console**: workload overview, Pod logs/events/terminal/file transfer, configmap & secret versioning, node SSH and container exec
- **Auditable**: task initiator, every status transition, and deployment-config changes (with snapshot) are persisted
- **Platform-configurable**: batch size, stale-task timeout and approval window are read from platform config with a 30 s TTL
- **Build logs over HTTP**: `GET /api/deploys/:id/logs` returns the Jenkins console log (a 404 with a reason when the build has not started yet) and the UI polls it. WebSocket is used where it is needed — interactive terminals and container attach — not for the log stream
- **Nacos Config Center**: Optional integration with Nacos to dynamically deliver sensitive configs (DB URL, tokens, etc.)
- **Distributed Tracing**: OpenZipkin integration for cross-service trace recording
- **Structured Logging**: Zap + Lumberjack with JSON format and automatic log rotation
- **Field-level encryption**: K8s tokens, Git tokens, registry passwords and SSH passwords/keys are AES-256-GCM encrypted by GORM hooks before they reach PostgreSQL
- **API Documentation**: Swagger UI at `/docs`

## 🚀 Deployment Capabilities

Deployment parameters are not hand-filled anymore. Each «application × environment» defines its Jenkins job,
build/deploy templates, image, target cluster and namespace in the deployment config. A deploy request only
picks an application and an environment; `DeployPreflight` resolves everything else and blocks the request
when something is missing — instead of failing at apply time.

### What one deploy does

```text
preflight → create task (per app×env mutex) → Jenkins build → push to Harbor
→ render manifest → server-side apply → wait for rollout → health check → record changed resources
```

| Step | Behaviour |
|---|---|
| Mutex | Only one in-flight task per «application × environment» (pre-check + partial unique index) |
| Rollout wait | 180s by default (`ZEBRA_DEPLOY_ROLLOUT_TIMEOUT_SECONDS`), progress written to the task message every 10s |
| Fast fail | ImagePullBackOff / ErrImagePull / CrashLoopBackOff / CreateContainerConfigError fail immediately; only pods of the **current ReplicaSet** are considered, stale bad pods do not poison a new deploy |
| Health check | After the pods are Ready, probe the app itself through the API-server Pod proxy |
| Change record | Records which resources were actually touched |
| On failure | Status FAILED with a human-readable reason; optional auto-rollback to the last successful version |

### Health-check conditions

Default: probe one pod, accept 2xx. All three conditions are optional:

| Field | Meaning |
|---|---|
| Expected status | `200` / `200-299` / `200,204` / `200,300-399`; empty = 200-299 |
| Body contains | e.g. `/readyz` returning `{"status":"ok"}` → put `status` |
| Headers | one `Key: Value` per line, for authenticated probes |

> `ProxyGet` cannot be used here: it turns non-2xx into an error and drops the status code, so
> "expect 503 while not ready" is impossible to express. We call the Pod proxy path directly instead.

### Supported resource kinds

| Client | Kinds |
|---|---|
| typed client | Deployment / Service / ConfigMap / Namespace |
| dynamic client (server-side apply) | StatefulSet / DaemonSet / CronJob / Job / Ingress / HPA / Secret / PVC / ServiceAccount / PDB |

Unknown kinds now fail loudly with the supported list — the old behaviour was "log a warning, return success",
which made people believe the workload was deployed when the cluster had nothing.

### Versions, rollback and cancel

| Capability | Detail |
|---|---|
| Version | Each task stores `image_tag`; rollback tasks carry `rollback_from` and a badge |
| History | `GET /api/deploys/:id/versions` — successful versions of the same app × env, rollback to any of them (skips build) |
| Auto rollback | Opt-in flag on the deployment config; triggers once, only when the status really becomes FAILED; a failing rollback task never rolls back again |
| Cancel | `POST /api/deploys/:id/cancel` — `CANCELLED` is terminal, the worker exits at the next stage boundary and the status cannot be overwritten by FAILED |

### Batch deploy (serial)

Multiple applications to the same environment, **one at a time** — parallel rollouts fight for node resources and
make failures impossible to attribute.

- The whole batch is validated up front: one bad application rejects the batch (no half-deployed state)
- All tasks are persisted, only the first one is queued; the next is released when the previous reaches a terminal state
- Failure policy: `stop` (default — remaining tasks are CANCELLED with a reason) or `continue`
- `ResumeBatches()` runs on the health ticker to release a task the process failed to queue before restarting

| Endpoint | Purpose |
|---|---|
| `POST /api/deploys/batch` | create a batch (env + application list + failure policy) |
| `GET /api/deploys/batch/:batchID` | batch detail and progress |
| `POST /api/deploys/batch/:batchID/cancel` | cancel the whole batch |
| `POST /api/deploys/batch/:batchID/retry` | retry from a sequence number (`{"from_seq": n}`) — already-deployed items are left alone |
| `POST /api/deploys/batch/:batchID/reorder` | reorder the not-yet-successful tasks (`{"task_ids": [...]}`) |

### Task state machine

Transitions are validated by an explicit table (`internal/service/task_status.go`) — an illegal transition
is rejected and logged, and the conditional update (`WHERE id = ? AND status = ?`) means a stale worker
cannot overwrite a state someone else already changed.

```text
PENDING            -> BUILDING | FAILED | CANCELLED
PENDING_APPROVAL   -> PENDING (approved) | CANCELLED (rejected or expired)
BUILDING           -> PUSHING  | FAILED | CANCELLED
PUSHING            -> DEPLOYING| BUILDING | FAILED | CANCELLED
DEPLOYING          -> SUCCESS  | BUILDING | FAILED | CANCELLED
FAILED             -> BUILDING
SUCCESS / CANCELLED -> terminal
```

A production task is switched to `PENDING_APPROVAL` straight after the row is inserted (before it is ever
queued), so it cannot reach `BUILDING` until someone approves. `PENDING -> FAILED` exists so a task whose
enqueue fails (Redis down) can still reach a terminal state with a reason instead of hanging forever.

### Production approval

A task whose environment has `type = prod` is **not queued** on creation:

```text
create task → deploy_approvals row (pending, expires) → task PENDING_APPROVAL
approve → task back to PENDING → enqueued
reject  → task CANCELLED
expire  → auto-rejected by the ticker (ExpireOverdueApprovals)
```

| Endpoint | Purpose |
|---|---|
| `GET /api/approvals` | pending approvals (default filter) |
| `GET /api/deploys/:id/approval` | the approval of one task: who asked, how long is left |
| `POST /api/deploys/:id/approve` · `/reject` | decide (self-approval is refused by the service, not by the UI) |

Whether an environment is "production" is decided by `environments.type`, not by its name — names change,
the type does not.

### Platform configuration (`platform_config`, 30 s hot reload)

| Key | Default | Effect | Restart needed |
|---|---|---|---|
| `cicd.deploy.max_batch_size` | 20 | max applications per batch (over the limit → 400 with "split the batch") | no |
| `cicd.task.stale_timeout_minutes` | 40 | tasks with no progress for this long are reclaimed as FAILED | **yes** (read once at ticker start) |
| `cicd.approval.timeout_minutes` | 30 | production approval window | no |
| `feature.deploy.auto_rollback_default` | false | default of "auto-rollback on failure" for **new** deployment configs | no |

Implementation: `internal/platformconfig/config.go` (30 s TTL cache, any error falls back to the default,
never blocks a deploy). Inside a container the control plane is reached at `host.docker.internal:4125` and
`ZEBRA_INTERNAL_TOKEN` must be injected — **without it there is no error, just the defaults forever**,
which is the first thing to inspect when "I changed the setting and nothing happened".

Two boundaries:

- `auto_rollback_default` applies **only to newly created** deployment configs; applying it to existing ones
  would silently make a fleet of old applications start rolling back.
- `AutoRollbackOnFailure` is a plain `bool` in the API, so "absent" and "explicitly false" are
  indistinguishable; making "absent → default" work needs `*bool` (a frontend contract change) — not done.

### Project-level authorisation

Applications and deploy tasks are constrained by project scope (`role_repos` ∪ RBAC user grants): you only
see applications of projects you can see, and only those can be deployed. Rollback goes through the same
guard — an early `rollback` handler missed it and let a restricted account create a rollback for somebody
else's task (fixed, with tests).

### Audit

| Record | Where |
|---|---|
| Task initiator | `deploy_tasks.operator` from the gateway's `X-User-Name`; rollbacks record the operator, auto-rollback records `system(auto-rollback)` |
| Deployment-config changes | `application_deployment_histories` (action / operator / summary / snapshot), `GET /api/application/template/:id/history` |
| Status transitions | `deploy_task_events`, one row per transition with the reason |

## 🗄️ Code Repository Service (Configuration → Code Repositories)

This section manages **sites**, not individual repositories: one GitLab/GitHub site is configured once with
an address and a token, and the dozens of repositories under it share that credential. "Projects → project
list" is where individual repositories live.

| Field | Meaning |
|---|---|
| Kind | `local` (self-hosted / intranet, often self-signed certificates) or `cloud` (public SaaS) |
| Platform | GitLab / GitHub / Gitee / Gitea / other HTTP-compatible |
| API address | for self-hosted, the site root (`https://gitlab.example.com`, **without** `/api/v4`) |
| Token | **write-only**: the API only returns `has_token`; leaving it empty on edit means "unchanged" |
| Skip TLS verification | for self-signed certificates; never on cloud sites |

| Endpoint | Purpose |
|---|---|
| `GET` / `POST /api/git-servers` | list (token masked) / create |
| `PUT` / `DELETE /api/git-servers/:id` | update / delete |
| `POST /api/git-servers/test` | test the **values currently in the form** (nothing saved yet) |
| `POST /api/git-servers/:id/test` | test the saved config, writes time / result / reason back to the row |
| `GET /api/git-servers/:id/projects?search=&page=&size=` | browse the site's projects (server-side paging, `imported` flag) |
| `POST /api/git-servers/:id/import-repos` | import the selected projects (`{project_ids}`) |
| `POST /api/git-servers/:id/sync-repos` | sync **all** visible projects, idempotent |
| `GET /api/git-servers/:id/project` · `/:id/refs` | one project's detail · its branches or tags |

Connectivity testing calls each platform's "current user" endpoint (`/api/v4/user` + `PRIVATE-TOKEN` for
GitLab, `/user` + bearer for GitHub, `/api/v1/user` for Gitea, `?access_token=` for Gitee) and translates
the failure into something readable: DNS failure / connection refused / timeout (8 s) / TLS verification
failure (suggests "skip verification") / 401 authentication failure.

Sync claims projects by the site-local project id (`repos.external_id`), so pressing it twice does not
create duplicates; archived projects are skipped and reported; legacy rows without `external_id` are
claimed by normalised clone URL.

Git refs for the build form come from `GET /api/deploys/git-refs?application_id=&env_id=`: application →
repository → the repository's git site → branches or tags, picked by the deployment config's
`build_source`. A repository with no site returns a readable error and the UI falls back to manual input.

> The test runs from **the network the CICD service lives in**. Inside a container `127.0.0.1` is the
> container itself — use the real host address (`host.docker.internal` for the Docker host).

## ☸️ Cluster & Node Operations

The same service doubles as the operations console, so nobody has to hand out `kubectl` access.

### Workload workbench

| Endpoint | Purpose |
|---|---|
| `GET /api/k8s/clusters/:id/namespaces` | namespaces (for the searchable dropdown) |
| `GET /api/k8s/clusters/:id/workloads` | Deployment/StatefulSet/DaemonSet overview with ready replicas, anomaly summary, CPU/memory |
| `GET /api/k8s/clusters/:id/workloads/:kind/:name/pods` | Pod list, **server-side** `keyword` (name or IP) filter plus `page`/`size`, returns `{total, records}` |
| `POST .../workloads/:kind/:name/restart` · `/scale` | restart (strategic merge patch) · scale replicas |
| `GET`/`PUT .../workloads/:kind/:name/resources` | read / raise requests & limits |

Metrics come from `metrics.k8s.io` and are returned as **null, not 0, when unavailable** — 0% reads as
"idle service" and hides a broken metrics-server (kind clusters need `--kubelet-insecure-tls`).

### Pod logs / events / terminal / files

| Endpoint | Purpose |
|---|---|
| `GET .../pods/:pod/logs` | `previous` (last container), `tail`, `since`; with `since > 0` only increments are returned and `tail` is ignored |
| `GET .../pods/:pod/events` | Pod events |
| `GET .../pods/:pod/terminal` | **WebSocket**, SPDY + TTY, tries `bash` then `sh`, supports resize |
| `GET .../pods/:pod/download?path=` | `application/x-tar`, directories included |
| `POST .../pods/:pod/upload` | multipart, single file up to 50 MB |
| `POST .../pods/:pod/exec` | one-shot non-interactive command |

### Diagnostic context bundle

`GET /api/k8s/clusters/:id/diagnose-context?namespace=&workload=&kind=` assembles the scene server-side:
workload status, Pod details, events, last 8 KB of each log, metrics, `recent_deploys` and a `trace_id`.

Pod selection: fetch everything (cap 1000), then group by health — not-ready / restarted / container not
running / previous exit code counts as abnormal. **All** abnormal Pods are included (max 10) plus 2 healthy
ones as a control, at most 12 in the bundle, and `summary` states "total Pods: N, abnormal: M". A service
with a hundred Pods therefore cannot have the broken one truncated away.

### Node SSH and containers

| Endpoint | Purpose |
|---|---|
| `GET /api/linux-machines/:id/terminal` | WebSocket, Go `x/crypto/ssh` → sshd; `RequestPty` is mandatory or `Shell()` fails |
| `GET /api/linux-machines/:id/containers/:cid/logs` | `since`-based increments (the UI de-duplicates by overlapping lines) |
| `GET /api/linux-machines/:id/containers/:cid/terminal` | `docker exec -it` into a container |
| `GET`/`POST /api/linux-machines/:id/download` · `/upload` | files on the node or inside a container (container paths go through `docker exec` + tar) |
| `POST /api/linux-machines/batch-command` | run one command across several hosts |

Why sessions used to die at 60 s: the forwarder passes `timeout` to `socket.create_connection`, and that
timeout stays on the socket — long-lived connections must `settimeout(None)`. On the nginx side
`proxy_read_timeout` / `proxy_send_timeout` must cover idle time (currently 3600 s).

## 🛠️ Technology Stack

| Category             | Component                                           |
| -------------------- | --------------------------------------------------- |
| Backend Framework    | Go 1.25 + Gin                                       |
| Database             | PostgreSQL + GORM v2                                |
| Task Queue           | Redis + Asynq (hibiken/asynq)                       |
| Configuration        | Viper (YAML + env vars) + Nacos (optional)          |
| Logging              | Zap + Lumberjack                                    |
| External Integrations| GitLab API, Jenkins API, Harbor API, Kubernetes SDK |
| Real-time            | WebSocket (gorilla/websocket)                       |
| Tracing              | OpenZipkin (openzipkin/zipkin-go)                   |
| API Documentation    | Swaggo + Swagger UI                                 |

## 🧭 Where ZebraCICD Sits in ZebraOps

It is the release and execution hub: wired to GitLab (code), Jenkins (pipelines), Harbor/registry (images),
Kubernetes (runtime) and Linux hosts (deployment targets).

**How the AI layer plugs in**: the assistant calls this service's REST API over MCP for "take a look / change
one thing", and every write goes through three gates:

1. **dry-run** — compute the impact first, persist nothing.
2. **Human approval** — an approval record is created; nothing executes until a person approves it.
3. **Verify + rollback** — after execution the real state is read back, and whitelisted fields can be
   reverted.

`exec` / `connect` style operations (remote shell, cluster connectivity checks) cannot be verified from the
service side — those stay a human judgement.

## 🌳 Directory Structure

```text
ZebraCICD/
├── config/               # Configuration loading (Viper)
│   ├── config.go         #   Config struct & env variable mapping
│   └── configs.yaml      #   Local default configuration
├── docs/                 # Swagger docs (generated by swag init)
├── internal/
│   ├── api/              # Gin route registration & request binding
│   ├── core/             # External system clients (GitLab / Jenkins / Harbor / K8s)
│   ├── fieldcrypt/       # Field-level encryption (AES-256-GCM) for credential columns
│   ├── handler/          # GORM database CRUD
│   ├── model/            # Data models (GORM + JSON, incl. credential_hooks.go)
│   ├── platformconfig/   # Platform settings client (30 s TTL, defaults on failure)
│   ├── service/          # Business orchestration
│   │   ├── deployService.go       # main pipeline: build → push → apply → ready → health check
│   │   ├── deployPreflight.go     # app × env → resolved release parameters, blocking items
│   │   ├── deploy_health.go       # rollout wait + fast fail
│   │   ├── deploy_health_spec.go  # status/body/header assertions + Pod proxy request
│   │   ├── deploy_changes.go      # YAML→JSON conversion + resource change diff
│   │   ├── deploy_apply_extra.go  # dynamic-client apply (StatefulSet/CronJob/Ingress…)
│   │   ├── deploy_preview.go      # dry-run preview before deploying
│   │   ├── deploy_autorollback.go # three-condition auto-rollback decision
│   │   ├── deploy_batch.go        # serial batch creation / release / resume after restart
│   │   ├── deploy_batch_ops.go    # batch retry-from-seq and reorder
│   │   ├── deploy_approvals.go    # production approval gate
│   │   ├── deploy_cancel.go       # cancel + version timeline
│   │   ├── gitServer*.go          # git site registry, connectivity test, sync/import
│   │   ├── k8sWorkload.go         # workload overview / pods / diagnose context
│   │   └── deployment_history.go  # deployment config change audit
│   ├── types/            # Common types & unified response structures
│   └── worker/           # Asynq Worker (async deploy task handler)
├── pkg/
│   ├── log/              # Zap logger initialization wrapper
│   ├── middleware/       # Request logging middleware
│   ├── nacos/            # Nacos client & config loader
│   ├── queue/            # Asynq Client / Server wrapper
│   ├── ssh/              # SSH client (Linux host operations)
│   └── timeutil/         # Time utilities (JSON serialization format)
├── scripts/              # Utility scripts
├── main.go               # Service entry point
├── LICENSE               # Apache License 2.0
├── NOTICE                # Attribution notice
└── go.mod
```

## ⚡ Quick Start

### Prerequisites

- Go 1.25+
- PostgreSQL (tables are auto-migrated on startup)
- Redis (task queue, default `localhost:6379`)

### Configuration

All settings can be provided via `config/configs.yaml` or environment variables with the `ZEBRA_` prefix:

| Config (YAML path)          | Environment Variable      | Description           | Default                       |
| --------------------------- | ------------------------- | --------------------- | ----------------------------- |
| `app.Port`                  | `ZEBRA_APP_PORT`          | Service port          | `4123`                        |
| `app.DatabaseURL`           | `ZEBRA_APP_DATABASEURL`   | PostgreSQL DSN        | —                             |
| `app.GitLabToken`           | `ZEBRA_APP_GITLABTOKEN`   | GitLab Private Token  | —                             |
| `app.GitLabURL`             | `ZEBRA_APP_GITLABURL`     | GitLab base URL       | `https://gitlab.com`          |
| `app.HarborURL`             | `ZEBRA_APP_HARBORURL`     | Harbor registry URL   | —                             |
| `app.JenkinsURL`            | `ZEBRA_APP_JENKINSURL`    | Jenkins URL           | —                             |
| `app.JenkinsUser`           | `ZEBRA_APP_JENKINSUSER`   | Jenkins username      | —                             |
| `app.JenkinsPass`           | `ZEBRA_APP_JENKINSPASS`   | Jenkins password/token| —                             |
| `redis.addr`                | `ZEBRA_REDIS_ADDR`        | Redis address         | —                             |
| `redis.password`            | `ZEBRA_REDIS_PASSWORD`    | Redis password        | —                             |
| `worker.concurrency`        | `ZEBRA_WORKER_CONCURRENCY`| Worker concurrency    | `3`                           |

### Run

```sh
# 1. Download dependencies
go mod tidy

# 2. Edit config/configs.yaml with your DB, GitLab, Jenkins, Harbor details
# 3. Start the service
go run main.go

# Or use the start script (auto-configures Nacos environment variables)
./start.sh
```

After startup:
- API Docs: http://127.0.0.1:4123/docs
- Swagger JSON: http://127.0.0.1:4123/docs/swagger.json

### Regenerate Swagger Docs

```sh
go install github.com/swaggo/swag/cmd/swag@latest
swag init -g main.go
```

### Credential encryption key

Credential columns (K8s token/CA/client cert+key, Git token, registry password, SSH password/private key,
cloud secret key) are encrypted by GORM `BeforeSave` hooks. The key comes from:

1. `ZEBRA_FIELD_KEY` — 32 bytes as hex or base64 (preferred), or
2. `ZEBRA_SECRET_KEY` — a SHA-256 of this value is used as the key, or
3. **neither set → plaintext mode**, with a warning in the log.

`Init()` runs at startup. Values without the `enc:v1:` prefix are returned untouched, so an existing
plaintext database keeps working and is re-encrypted row by row as records are rewritten.

## 🔧 Nacos Config Center (Optional)

When Nacos is configured, the service pulls sensitive configs (DB URL, GitLab token, etc.) from Nacos on startup, overriding local `configs.yaml`.

```sh
export NACOS_SERVER_ADDR="localhost:8848"
export NACOS_NAMESPACE="zebra-dev"   # Leave empty to use public namespace
export NACOS_USERNAME="nacos"
export NACOS_PASSWORD="nacos"
export NACOS_GROUP="DEFAULT_GROUP"
```

If `NACOS_SERVER_ADDR` is not set, Nacos integration is automatically skipped and the service uses local config only.

## ☸️ Kubernetes Cluster Integration

Register a cluster's `apiServer`, `token`, and CA certificate via the API or frontend. The deploy service retrieves the client dynamically at deploy time.

For initial cluster onboarding, create a dedicated ServiceAccount and obtain its token:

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
# Get token (Kubernetes < 1.24)
SECRET_NAME=$(kubectl get serviceaccount zebra-sa -o jsonpath='{.secrets[0].name}')
kubectl get secret $SECRET_NAME -o jsonpath='{.data.token}' | base64 -d

# Kubernetes 1.24+
kubectl create token zebra-sa --duration=87600h
```

## 🤝 Contribution Guidelines

Welcome contributions. Before submitting a Pull Request, please ensure:

- Code is formatted with `go fmt`
- New API endpoints have Swagger annotations and `swag init` has been re-run
- Key business logic has unit test coverage

Please file issues at [Issues](https://github.com/ZebraOps/ZebraCICD/issues).

## 💬 Contact

- Email: iamnumachen@gmail.com
- GitHub Issue: [Submit an issue](https://github.com/ZebraOps/ZebraCICD/issues/new)

## ⚠️ Known Limitations

- **Credentials are only encrypted when a key is configured.** Without `ZEBRA_FIELD_KEY` /
  `ZEBRA_SECRET_KEY` the service starts in plaintext mode (a warning is logged, it does not fail). Rows
  written before field-level encryption existed also stay plaintext until they are rewritten, because
  decryption passes unprefixed values through. And GORM map-style updates (`Updates(map[string]any{...})`)
  bypass model hooks — credential writes must use the struct form.
- **File downloads are buffered in memory.** `DownloadTar` / `DownloadPath` return the whole `[]byte` and the
  handler writes it with `c.Data`, so downloading a large directory can exhaust the process. Uploads are
  capped at 50 MB per file; downloads are not streamed.
- **Multi-replica operation has never been tested.** There is no leader election: every replica runs the
  10-minute stale-task reclaimer and the batch resumer, so two replicas can both decide a batch is idle and
  release the same next task. The per-app×env deploy mutex is a database index, but the ticker side is
  single-replica by assumption.
- **Jenkins integration depends on network reachability** — timeouts and bad credentials both surface as a
  generic 500, with the real reason only in the logs.
- **Concurrent deploys of different applications can still overwrite the same shared ConfigMap** — the mutex
  is per application × environment, not per resource.
- **Health-check headers can only be static values** — referencing a cluster Secret is not supported, so
  authenticated probes need the token written into the application config in plaintext.
- **Workload metrics require metrics-server** — without it the console shows `null` (not 0), by design.
- **Batch ordering is fixed once created** — it can be reordered through
  `POST /api/deploys/batch/:batchID/reorder`, but only for tasks that have not succeeded.

## 📄 License

This project is licensed under the Apache License 2.0 — see [LICENSE](./LICENSE) for the full text and
[NOTICE](./NOTICE) for attribution.

## 🧪 Testing & Quality

- **174 top-level `Test*` functions across 9 packages** (`internal/api`, `internal/core`, `internal/fieldcrypt`,
  `internal/service`, `internal/types`, `internal/worker`, `pkg/middleware`, `pkg/nacos`, `pkg/timeutil`),
  plus table-driven subtests. Run with `go test ./...`; `go build ./...` must stay clean
  (`GOTMPDIR` occasionally needs to point at a local temp dir on Windows).
- The release path has guards for the behaviour that is expensive to get wrong: state-machine transitions,
  rollout waiting and fast fail, health-check assertions, the three auto-rollback conditions, YAML→JSON type
  convergence, deployment history deliberately having no foreign key (otherwise a config can never be
  deleted), batch serialisation and stop-on-failure.
- Real-chain verification was done on a kind cluster (context `kind-zebra`): deleting Pods, rolling a
  Deployment, changing an application (`/readyz` → `/healthz`), including approval and rollback.

## 🔐 Credentials & configuration

This repository contains **no real credentials**:

- `.env` / `deploy/local/stack.env` stay out of version control (only `.env.example` /
  `stack.env.example` templates exist).
- `config/configs.yaml` carries empty `DatabaseURL`, `JWTSecret`, `JenkinsPass`, `GitLabToken`,
  `redis.password` fields; everything is injected through environment variables.
- For local runs: `cp .env.example .env` and fill in your own values.

| Variable | Purpose |
|---|---|
| `SECRET_KEY` / `ZEBRA_GW_APP_JWTSECRET` | JWT signing key — must match RBAC and the gateway |
| `PG_*` / `ZEBRA_APP_DATABASEURL` | PostgreSQL connection |
| `ZEBRA_APP_JENKINSPASS`, `ZEBRA_APP_GITLABTOKEN` | External system credentials |
| `ZEBRA_FIELD_KEY` / `ZEBRA_SECRET_KEY` | Credential field encryption key (see above) |
| `ZEBRA_INTERNAL_TOKEN` | Read platform config from the control plane |

> Early commits may still contain plaintext passwords. The repository is private, but **rotating** the
> Jenkins / GitLab / PostgreSQL credentials and keeping the new values only in your local `.env` is the
> safer default.

## 🔗 Related repositories

The platform is split by repository, all hosted in the private ZebraOps GitLab group:

| Repository | Role |
|---|---|
| [zebra-admin](https://gitlab.com/zebra-ops/zebra-admin) | Frontend console |
| [zebra-gateway](https://gitlab.com/zebra-ops/zebra-gateway) | Gateway (auth + reverse proxy) |
| [zebra-rbac](https://gitlab.com/zebra-ops/zebra-rbac) | Identity and permission centre |
| [zebra-cicd](https://gitlab.com/zebra-ops/zebra-cicd) | Release / Kubernetes execution hub (this repo) |
| [zebra-rag](https://gitlab.com/zebra-ops/zebra-rag) | Knowledge base and retrieval |
| [zebra-agent](https://gitlab.com/zebra-ops/zebra-agent) | AI layer: MCP tool surface + assistant |
| [zebra-alert](https://gitlab.com/zebra-ops/zebraalert) | Alert intake and response |
| [zebra-job](https://gitlab.com/zebra-ops/zebrajob) | Scheduler and orchestration |
| [zebra-ops](https://gitlab.com/zebra-ops/zebraops) | Project front door + one-command demo stack |
| [zebra-web](https://gitlab.com/zebra-ops/zebraweb) | Marketing site |

## 📚 Documentation

- Platform architecture, AI-native design, operations manual, roadmap: `ZebraAgent/docs/` (ARCHITECTURE / AI-NATIVE / OPERATIONS / ROADMAP)
- Project front door and one-command demo stack: `../zebra-ops`
