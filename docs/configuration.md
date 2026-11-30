# 配置参考（本仓库）

来源：`config/configs.yaml` 或环境变量（前缀 `ZEBRA_APP_`）。改完需重启。

| 变量 | 说明 |
|---|---|
| `ZEBRA_APP_PORT` | 4123 |
| `ZEBRA_APP_DATABASEURL` | PostgreSQL（`zebra_cicd`） |
| `ZEBRA_FIELD_KEY` | 字段级加密密钥（AES-256-GCM）。**必须稳定**，换了已存凭据解不开 |
| `ZEBRA_APP_GITLABURL` / `ZEBRA_APP_GITLABTOKEN` | GitLab 集成 |
| `ZEBRA_APP_JENKINSURL` / `_USER` / `_PASS` | Jenkins |
| `ZEBRA_APP_HARBORURL` | Harbor |
| `ZEBRA_REDIS_ADDR` / `ZEBRA_REDIS_PASSWORD` | Redis（Asynq 任务队列） |
| `ZEBRA_INTERNAL_TOKEN` | 读平台配置（`host.docker.internal:4125`） |
| `ZEBRA_DEPLOY_ROLLOUT_TIMEOUT_SECONDS` | 就绪等待，默认 180 |

平台开关：`cicd.deploy.max_batch_size`、`cicd.task.stale_timeout_minutes`（需重启）。
