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
| 2026-12-06 | T11 | 模型广场供应商面板：各供应商报价、指标与账户级供应商开关 | `web/src/features/pricing/`、`web/src/features/profile/types.ts`、`web/src/i18n/` |
| 2026-12-06 | T12 | 密钥表单与列表显示路由策略 | `web/src/features/keys/`、`web/src/i18n/` |
| 2026-12-06 | T14 | 请求热路径 SQL 守护测试（登记余额同步写等例外） | `e2e/hotpath/` |
| 2026-12-06 | T15 | Redis 熔断与等待预算、转发鉴权快照、降级时数据库条件预扣与准入、余额纪元、可重试 503 | `common/redis*.go`、`common/rate-limit.go`、`middleware/`、`model/relay_auth_snapshot.go`、`model/quota_reserve.go`、`model/user*.go`、`model/token*.go`、`service/billing_session.go`、`service/funding_source.go`、`service/quota.go`、`service/channel_affinity.go`、`controller/relay.go`、`i18n/` |
| 2026-12-06 | T16 | 集群部署样例（compose、nginx）与服务器验证清单 | `deploy/` |
| 2026-12-06 | T19 | 数据库写回失败的余额扣减进入持久待写队列并恢复后补写；待写期间拒绝旧余额回填；订阅补扣加法饱和 | `model/quota_reserve.go`、`model/utils.go`、`model/user*.go`、`model/token*.go`、`model/subscription.go` |
| 2026-12-06 | T20 | 按渠道的首字节超时与单次请求超时：超时可重试、计为失败样本、不触发自动禁用；流式输出前重试、输出后报错并按已产生用量结算 | `relaykit/dto/channel_settings.go`、`relaykit/types/error.go`、`relay/channel/attempt_timeout.go`、`relay/channel/api_request.go`、`relay/channel/{openai,claude,gemini,aws,coze,dify,replicate,providerplugin,volcengine}/`、`relay/helper/`、`relay/mjproxy_handler.go`、`service/midjourney.go`、`service/request_policy.go`、`service/relay_error.go`、`service/channel.go`、`pkg/perf_metrics/outcome.go`、`model/channel.go`、`controller/channel-test.go`、`i18n/`、`common/log_text.zh-CN.json`、`web/src/features/channels/`、`docs/channel/` |
| 2026-12-06 | T21 | 渠道表单：所属供应商置顶必填、多供应商提示、缺少基准价的模型提示、价格规则说明 | `web/src/features/channels/`、`web/src/i18n/` |
| 2026-12-06 | T22 | 每次失败的上游尝试按实际供应商记指标样本；Coze 轮询受单次超时约束 | `controller/relay.go`、`pkg/perf_metrics/`、`relay/channel/coze/` |
| 2026-12-06 | 派发人 | 新增供应商添加渠道表单说明 | `docs/channel/supplier_channel_form.md` |
| 2026-12-06 | T23 | 服务器测试工具包：标准库假上游、测试数据脚本；验证清单补齐 SV14–SV16；部署说明的密钥文件权限改为 0600 | `deploy/testkit/`、`deploy/server-checklist.md`、`deploy/README.md` |
| 2026-12-06 | T24、T24b | 固定价格模型的语音、转写、翻译和 Realtime 按固定价 × 组倍率扣费（上游此处按零单价结算）；预扣决策与固定价 Chat 一致 | `types/price_data.go`、`relay/helper/price.go`、`relay/request_billing.go`、`relay/audio_handler.go`、`service/quota.go`、`e2e/hotpath/` |
| 2026-12-06 | T25 | 数据库不可用导致无法确认密钥时返回 503、`Retry-After: 1`、`auth_unavailable`，响应不含数据库细节 | `middleware/auth.go` |
| 2026-12-06 | T26 | Redis 不可用时站点、管理接口和邮件限流改用本节点内存限流，阈值不变（上游此处返回 500） | `middleware/rate-limit.go`、`middleware/email-verification-rate-limit.go`、`middleware/model-rate-limit.go` |
