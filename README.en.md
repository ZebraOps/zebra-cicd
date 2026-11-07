<div align="center">
  <h1>Zebra-CICD</h1>
  <span><a href="./README.md">中文</a> | English</span>
</div>

## 📖 Project Introduction

Zebra-CICD is the CI/CD management service of the ZebraOps cloud-native operations platform, built with Go 1.25 + Gin. It provides unified management of code repositories, build templates, image registries, deployment templates, environments, and Kubernetes clusters. The full pipeline — GitLab code fetch → Jenkins build trigger → Harbor image push → Kubernetes rolling deploy — is orchestrated as an async task queue (Redis + Asynq), with real-time build log streaming via WebSocket.

## ✨ Key Features

- **Multi-resource Management**: Code repos, applications, build/deployment templates, cloud providers, image registries, environments, K8s clusters, and Linux hosts — all in one place
- **End-to-End Deployment**: GitLab → Jenkins → Harbor → Kubernetes rolling release
- **Async Task Queue**: Redis + Asynq. Deploy tasks are **not retried automatically** (`MaxRetry(0)`) — a retry would rebuild, flip statuses back and forth and re-trigger auto-rollback. Failure is terminal; handle it by redeploy or rollback
- **Application × environment driven**: Jenkins job / templates / image / cluster / namespace all come from the deployment config; missing items block the request before anything runs
- **Ready means actually ready**: wait for rollout, then probe the app itself through the Pod proxy (expected status / body substring / headers configurable)
- **Rollback & cancel**: version timeline with rollback to any historical version; in-flight tasks can be cancelled
- **Batch deploy**: multiple applications to one environment, executed **serially**, stop-on-failure or continue
- **Auditable**: task initiator, every status transition, and deployment-config changes (with snapshot) are persisted
- **WebSocket Logs**: Real-time Jenkins build log streaming to the frontend
- **Nacos Config Center**: Optional integration with Nacos to dynamically deliver sensitive configs (DB URL, tokens, etc.)
- **Distributed Tracing**: OpenZipkin integration for cross-service trace recording
- **Structured Logging**: Zap + Lumberjack with JSON format and automatic log rotation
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

### Audit

| Record | Where |
|---|---|
| Task initiator | `deploy_tasks.operator` from the gateway's `X-User-Name`; rollbacks record the operator, auto-rollback records `system(auto-rollback)` |
| Deployment-config changes | `application_deployment_histories` (action / operator / summary / snapshot), `GET /api/application/template/:id/history` |
| Status transitions | `deploy_task_events`, one row per transition with the reason |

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
│   ├── handler/          # GORM database CRUD
│   ├── model/            # Data models (GORM + JSON)
│   ├── service/          # Business orchestration (build, deploy, application, etc.)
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

## 📄 License

[MIT](LICENSE)