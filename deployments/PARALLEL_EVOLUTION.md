# WeKnora Fork 并行演进指南

本仓库为 [Tencent/WeKnora](https://github.com/Tencent/WeKnora) 的二次开发 Fork。为了让后续可以低成本持续合入官方新版本，同时保护所有自研定制特性，本仓库采用了**基线缝合 + 隔离边界**的并行演进机制。

---

## 1. Git 远端与分支拓扑

* `origin`：你的私有/个人 Fork（`https://github.com/linlinO/WeKnora.git`）
* `upstream`：官方仓库（`https://github.com/Tencent/WeKnora.git`）
* 历史备份标签：`backup/before-upstream-sync-20261215`（指向合并前的原始 `109c2bc`）

### 日常同步官方更新的标准流程

由于已完成官方基线 `33c0333ec` 的祖先缝合，今后每次同步官方只需执行标准三路合并（**无需 force push**）：

```bash
# 1. 拉取官方最新代码
git fetch upstream --tags

# 2. 基于当前 main 新建同步分支（避免直接污染 main）
git checkout main
git checkout -b sync/upstream-$(date +%Y%m%d)

# 3. 执行三路合并（仅在双方改到同一行时才需要解决冲突）
git merge upstream/main

# 4. 运行编译与核心单测，验证通过后合回 main
go test ./internal/database/... ./internal/clarification/... ./internal/feedback/... ./internal/evolution/... ./internal/qainsights/... ./internal/datasource/connector/wecomdriveim/...
cd frontend && npm run build && cd ..
```

---

## 2. 防止与官方冲突的四大开发规范

### 2.1 数据库迁移严格隔离（绝不触碰官方编号）
* **禁止**在 `migrations/versioned/` 和 `migrations/sqlite/` 中新增自定义 SQL 文件。
* 所有定制表/字段迁移统一放到：
  * PostgreSQL：`migrations/custom/versioned/0000XX_<name>.{up,down}.sql`
  * SQLite：`migrations/custom/sqlite/0000XX_<name>.{up,down}.sql`
* 定制迁移由 `internal/database/custom_migration.go` 通过独立的 `custom_schema_migrations` 表自动跟踪执行，永远不会与官方的 `schema_migrations` 撞号。
* 编写定制 SQL 时尽量使用 `IF NOT EXISTS` / `ADD COLUMN IF NOT EXISTS` 保证幂等。

### 2.2 路由、Handler、Package 与官方命名解耦
* 新增定制功能优先使用独立文件、独立 package 和独立路由前缀：
  * 回答反馈：`internal/feedback/`、`internal/handler/answer_feedback*.go`、`internal/router/routes_feedback.go`
  * 知识纠偏与演进：`internal/evolution/`、`internal/handler/knowledge_evolution.go`、`routes_knowledge_evolution.go`
  * 问答洞察：`internal/qainsights/`、`internal/handler/qa_insights.go`、`routes_qa_insights.go`
  * 员工记忆管理：`internal/handler/employee_memory_admin.go`（路由 `/api/v1/admin/employee-memory/*`，与官方 `/api/v1/admin/memory/*` 共存）
  * 企微 IM 凭证微盘同步：`internal/datasource/connector/wecomdriveim/`（数据源类型 `wecom_drive_im`，与官方 `wecom_drive` 共存）
  * 故障问答澄清校验：`internal/clarification/`、`internal/application/service/chat_pipeline/clarification_guard.go`

### 2.3 最小化侵入官方核心文件
* 修改 `internal/container/container.go`、`internal/router/router.go`、`internal/im/service.go`、`frontend/src/router/index.ts` 等高频文件时，尽量只加 **1~3 行注册/钩子调用**，将核心实现放在独立文件（如 `wecom_datasource.go`、`datasource_wecom.go`、`routes_*.go`）中。

### 2.4 线上旧库（`192.168.20.15`）首次升级步骤
首次将 `sync/upstream-20261215` 部署到已运行旧版（`109c2bc`）的 `192.168.20.15` 环境时：

1. 备份数据库：`pg_dump -Fc -U postgres -d weknora > weknora_pre_upgrade_20261215.dump`
2. 停止旧版 app 容器
3. 执行一次性平滑迁移脚本：
   ```bash
   psql -v ON_ERROR_STOP=1 -U postgres -d weknora -f deployments/192.168.20.15/upgrade-to-upstream-20261215.sql
   ```
4. 启动新版镜像：启动时将自动补跑官方迁移 `000109..000144`，并校验 `custom_schema_migrations`（已处于版本 `10`，直接跳过）。
