# 修改声明与记录

本仓库是 [New API](https://github.com/QuantumNous/new-api) 的修改版，基于上游提交 `6e40d9a63`（2026-12-04），自 2026-12-06 起进行修改。

本修改版继续采用 [GNU Affero General Public License v3.0](./LICENSE)，[NOTICE](./NOTICE) 中的附加条款继续适用。

| 日期 | 任务编号 | 修改摘要 | 涉及目录 |
| --- | --- | --- | --- |
| 2026-12-06 | T01 | 新增修改声明、README 提示和署名基线检查 | 仓库根目录、`compliance/` |
| 2026-12-06 | T02 | `/api/status` 增加构建提交号、源码地址、上游地址和协议标识；构建时写入提交号；缺少源码地址时启动告警 | `common/`、`controller/`、`Dockerfile*`、`makefile`、`main.go` |
| 2026-12-06 | T03 | 常驻法律信息条（署名原文、上游链接、源码、法律信息）和 `/legal` 页面 | `web/src/components/layout/`、`web/src/features/legal/`、`web/src/features/about/`、`web/src/features/auth/`、`web/src/routes/`、`web/src/i18n/` |
| 2026-12-06 | T04 | 供应商 × 模型倍率及统一取值函数，覆盖全部计费路径，消费日志记录倍率来源 | `setting/ratio_setting/`、`service/`、`relay/helper/`、`controller/relay.go`、`model/option.go`、`types/` |
| 2026-12-06 | T05 | 供应商展示资料配置；按模型 × 供应商的内存指标快照 | `setting/supplier_setting/`、`service/supplierstats/`、`pkg/perf_metrics/`、`model/option.go`、`main.go` |
| 2026-12-06 | T06 | 订阅资格检查改为进程内缓存，写入点即时失效 | `model/subscription*.go`、`service/billing_session.go` |
| 2026-12-06 | T07 | 消费日志与转发错误日志改为异步批量写入，故障落盘、回放去重、坏行隔离 | `model/log*.go`、`model/usedata.go`、`common/`、`main.go` |
| 2026-12-06 | T08 | 额度统计批量更新分片、失败重试、退出落盘与重放去重、坏行隔离，默认开启（余额仍同步写） | `model/utils.go`、`model/user.go`、`model/channel.go`、`common/`、`main.go` |
| 2026-12-06 | T09 | 每密钥路由策略（手动、价格、速度、均衡）与账户级供应商开关；`tokens.route_strategy` 列 | `service/`、`controller/`、`model/token*.go`、`middleware/auth.go`、`relaykit/dto/`、`relay/responses_websocket.go`、`router/`、`i18n/` |
| 2026-12-06 | T10 | `/api/pricing` 返回供应商资料与模型倍率；新增 `/api/pricing/supplier-stats`；倍率加载跳过非法值 | `controller/pricing.go`、`model/pricing.go`、`router/`、`middleware/access_token_routes.go`、`setting/ratio_setting/` |
| 2026-12-06 | T13 | 管理端供应商资料与供应商模型倍率设置界面 | `web/src/features/system-settings/models/`、`web/src/i18n/` |
| 2026-12-06 | T17 | 跨供应商重试换到更贵的供应商时，发送前按新价补足预扣 | `controller/relay.go`、`relay/helper/price.go`、`service/tiered_settle.go` |
| 2026-12-06 | T18 | 计费模型名归一函数共用于转发计价、路由排序和定价接口；等级专属倍率保存时拒绝非法值 | `service/group.go`、`service/route_strategy.go`、`relay/helper/price.go`、`controller/pricing.go`、`model/option.go` |
