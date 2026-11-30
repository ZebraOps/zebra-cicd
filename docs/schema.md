# 数据模型（本仓库）

所属库：`zebra_cicd`。迁移方式：GORM AutoMigrate（19 张表）。

## 表

| 分类 | 表 |
|---|---|
| 发布 | `deploy_tasks`、`deploy_task_events` |
| 资产 | `repos`、`applications`、`application_deployments`(+`_histories`)、`environments`、`cloud_providers` |
| 模板 | `build_templates`(+`template_histories`)、`deployment_templates`(+history)、`param_templates` |
| 基础设施 | `k8s_clusters`、`servers`、`image_repositories`、`git_servers`、`languages` |
| 审计 | `audit_logs` |

## 要点

- 凭据字段（K8s token / Git token / SSH key / Harbor 密码）以 `enc:v1:` 前缀 AES-256-GCM 加密。
- `deploy_tasks` 部分唯一索引：同一「应用×环境」只允许一条活跃任务。
- 任务状态机 PENDING→BUILDING→PUSHING→DEPLOYING→SUCCESS/FAILED/CANCELLED（CANCELLED 终态）。


> 平台级数据模型汇总见 `zebra-ops/docs/data-model.md`。
