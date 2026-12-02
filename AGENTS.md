# CompeManage 后端

## 业务入口

从 `routes/routes.go` 核对请求方法、路由组和权限，再定位处理函数。下表文件位于 `controllers/`。

| 任务 | API 入口 | 优先查看 |
| --- | --- | --- |
| 赛事目录、年份和申报 | `/api/comp`、`/api/declare` | `comp_controller.go`、`competition_year_controller.go`、`declare_controller.go` |
| 报名配置、报名审核和作品 | `/api/reg` | `register_controller.go` |
| 获奖填报、补录和审核 | `/api/award` | `award_import.go`、`award_import_unified.go`、`award_controller.go` |
| 获奖附件和汇总上报 | `/api/award` | `award_export.go`、`award_report.go` |
| 专家评审 | `/api/review` | `review_controller.go` |
| 登录、角色和用户管理 | `/api/login`、`/api/cas`、`/api/perm` | `auth_controller.go`、`cas_controller.go`、`permission_controller.go`、`user_controller.go` |

- 路由组和操作路径在源码中分开。例如查统一导入预览，用 `rg -n -F -- '/import/unified/preview' routes/routes.go`，随后在 `controllers/` 查命中的函数。
- 权限问题依次核对路由中间件、`middleware/auth.go`、`controllers/access_scope.go` 和业务本身的条件。默认角色授权查 `database/seed.go`。院级管理员的申报审核按项目来源划分，正式赛事业务按赛事所属单位划分。[数据流转与权限速查](../docs/数据流转与权限速查.md)
- 配置、迁移或启动查 [README](README.md) 的对应小节。需要核对代码或测试约定时查[开发规范](CLAUDE.md)。

## 验证

- 在后端仓库根目录按受影响的包和实际测试名运行。统一导入示例为 `go test ./controllers -run '^TestUnifiedAwardMatching$'`，相关测试集中在 `controllers/award_import_unified_test.go`。
- 共用中间件、路由和跨包变更按实际影响扩大测试范围。全量检查用 `go test ./...` 和 `go vet ./...`。文档变更核对引用路径和命令。
