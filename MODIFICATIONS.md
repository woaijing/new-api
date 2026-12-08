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
| 2026-12-07 | T27 | 供应商入驻：申请、站方审核（一个供应商对应一个分组和一个账号）、暂停与恢复；供应商资料；路由排除暂停的供应商 | `model/supplier*.go`、`controller/supplier*.go`、`router/supplier-router.go`、`middleware/supplier_auth.go`、`middleware/access_token_routes.go`、`setting/supplier_setting/` |
| 2026-12-07 | T28 | 供应商自管渠道：字段白名单、密钥只写不读、自动测试通过后才能启用、站方停用、防内网探测的专用传输；渠道归属记录 | `model/channel*.go`、`model/supplier_channel*.go`、`controller/supplier_channel*.go`、`service/supplier_channel_http.go`、`relay/` |
| 2026-12-07 | T29 | 供应商自助定价：只改本分组各模型倍率，限制在站方上下限内，立即生效并留改价历史；报价函数统一 | `model/supplier_pricing.go`、`model/pricing.go`、`controller/supplier_pricing.go` |
| 2026-12-07 | T30、T30b | 供应商结算：按日汇总、周账单、7 天冻结、提现与标记已付、只追加的流水；供应商流量记消费日志不受开关影响 | `model/supplier_usage_daily.go`、`model/supplier_finance.go`、`model/log.go`、`model/option.go` |
| 2026-12-07 | T31 | 供应商数据：本渠道的请求记录与统计（不含用户名、密钥名和 IP） | `controller/supplier_stats.go`、`model/supplier_logs.go` |
| 2026-12-07 | T35 | 供应商按用户 ID 拉黑，路由排除 | `model/supplier_user_block.go`、`service/group.go` |
| 2026-12-07 | T36 | 模型元数据：上下文长度、最大输出、输入输出模态、能力、发布时间 | `model/model_meta.go`、`controller/model_meta.go`、`web/src/features/models/` |
| 2026-12-07 | T37、T37b、T44 | 供应商公开资料与概览（模型数、起步价、最大上下文、近 7 天可用率）；各策略首选供应商；概览读取不加全局锁 | `controller/pricing*.go`、`model/pricing.go`、`setting/` |
| 2026-12-07 | T38 | 缓存命中率指标；按天可用率汇总与查询接口；站点时区设置 | `pkg/perf_metrics/`、`controller/pricing_uptime.go`、`setting/operation_setting/` |
| 2026-12-07 | T43 | 站点时区统一用于结算和统计；收入按渠道所有者归属；供应商资料新增长介绍和官网 | `model/supplier*.go`、`controller/supplier*.go` |
| 2026-12-07 | T45 | 计费表达式为空的模型在定价目录中不显示计费模式（与实际计价一致） | `model/pricing.go` |
| 2026-12-07 | T46 | 按模型和供应商返回近 7 天可用率；标记已付时备注可选；模型目录抽成可复用组件 | `pkg/perf_metrics/daily.go`、`model/supplier_finance.go`、`web/src/features/pricing/` |
| 2026-12-07 | T47 | 状态接口返回入驻开关和站点时区；供应商接口返回允许的渠道类型 | `controller/misc.go`、`controller/supplier.go` |
| 2026-12-07 | T48 | 插件保留路径加入 `/supplier`、`/suppliers-admin`、`/suppliers`、`/legal` | `pkg/jsplugin/host.go` |
| 2026-12-07 | T32、T33 | 供应商控制台前端；管理端供应商审核、结算、打款和设置，站方渠道列表显示所属供应商 | `web/src/features/supplier-console/`、`web/src/features/suppliers-admin/`、`web/src/features/channels/`、`web/src/routes/`、`web/src/i18n/` |
| 2026-12-07 | T39、T40、T41、T42 | 模型目录筛选与排序、模型详情增强、供应商列表页与供应商页、模型对比 | `web/src/features/pricing/`、`web/src/features/suppliers/`、`web/src/stores/model-comparison-store.ts`、`web/src/routes/`、`web/src/i18n/` |
| 2026-12-07 | T34 | 服务器验证清单 SV17–SV25；升级时先起主节点；测试工具包加入供应商测试数据和假上游新模式 | `deploy/server-checklist.md`、`deploy/README.md`、`deploy/testkit/` |
| 2026-12-08 | T50、T50b | 供应商渠道：多密钥（随机或轮询，单密钥自动停用）、备注、默认测试模型、保存前拉取模型、缺少基准价提示；候选渠道类型与开放子集分开；站方后台按同一份字段规则编辑供应商渠道，按标签批量操作和上游模型应用跳过供应商渠道 | `controller/supplier_channel.go`、`controller/channel.go`、`controller/channel_upstream_update.go`、`controller/channel-test.go`、`model/supplier_channel.go`、`model/channel.go`、`model/channel_cache.go`、`router/supplier-router.go`、`middleware/access_token_routes.go` |
| 2026-12-08 | T50c | 上游错误正文写进日志前，替换掉本次请求所用的渠道密钥 | `service/error.go`、`relay/*_handler.go` |
| 2026-12-08 | T50d、T50e | 编辑渠道时先检查 `status` 字段，并且只读取一次渠道；插件保留键加入 `legal`、`supplier`、`suppliers`、`suppliers-admin` | `controller/channel.go`、`pluginkit/host.go`、`pluginkit/v1.md` |
| 2026-12-08 | T51、T52 | 供应商控制台的渠道表单重做（抽屉）；管理端的供应商渠道模式、按所属供应商筛选、批量操作提示、候选类型设置；更新渠道表单文档 | `web/src/features/supplier-console/`、`web/src/features/channels/`、`web/src/features/suppliers-admin/`、`web/src/i18n/`、`docs/channel/supplier_channel_form.md`、`docs/channel/other_setting.md` |
| 2026-12-08 | T53、T53b | 模型广场、模型详情、供应商页打磨：面向用户的页面只用供应商展示名，不再显示内部分组名；删除模拟的限速表、参数表和应用排行；供应商表改为响应式；详情页统一分段结构并加关键数字卡；供应商列表过滤没有模型的供应商并调整排序 | `web/src/features/pricing/`、`web/src/features/suppliers/`、`web/src/features/performance-metrics/__tests__/`、`web/src/i18n/` |
| 2026-12-08 | T54 | 模型广场返工：窄屏下供应商表改为按内容撑开的卡片，指标全缺时只显示"暂无数据"；供应商筛选不再列出没有模型的分组；简繁中文里 Vendor 改译"厂商"；去掉与实际选路不符的"你的默认供应商顺序"；服务器地址是本机而页面不是本机时，示例地址改用页面地址 | `web/src/features/pricing/`、`web/src/features/keys/`、`web/src/features/chat/`、`web/src/features/dashboard/`、`web/src/lib/example-api-address.ts`、`web/src/i18n/` |
| 2026-12-08 | T55 | 登录续期不再和登录共用限速：有效会话按会话计数（默认 20 分钟 120 次），无效凭据单独按 IP 计数；超限返回 429 且不轮换凭据；冷启动时续期 429 不再跳登录页 | `router/api-router.go`、`middleware/rate-limit.go`、`common/constants.go`、`common/init.go`、`controller/auth_session.go`、`service/auth_session.go`、`model/user_session.go`、`web/src/lib/auth-session.ts`、`web/src/routes/_authenticated/route.tsx` |
| 2026-12-08 | T56、T56b | 24 小时按小时可用率：接口的小时点带样本数，新增模型广场汇总和供应商（合计及分模型分页）的 24 小时序列；模型详情供应商表、模型卡片、供应商列表和供应商页加 24 格状态条 | `model/perf_metric.go`、`pkg/perf_metrics/`、`controller/perf_metrics.go`、`controller/pricing_suppliers.go`、`web/src/features/pricing/`、`web/src/features/suppliers/`、`web/src/features/performance-metrics/`、`web/src/lib/status-query.ts`、`web/src/stores/system-config-store.ts`、`web/src/i18n/` |
| 2026-12-08 | T57、T58 | 管理端恢复供应商渠道的编辑入口；渠道类型被关闭时给出说明和专门的错误信息；手动测试渠道时日志和响应里替换掉渠道密钥；供应商渠道类型接口返回密钥上限和是否允许 http | `controller/supplier_channel.go`、`controller/channel-test.go`、`web/src/features/channels/`、`web/src/features/supplier-console/`、`web/src/i18n/` |
| 2026-12-08 | T59、T59b | 多节点下 24 小时可用率的当前小时按全部节点合计：读取 Redis 中各节点的实时桶，和数据库加本节点内存的数据取请求数较大的一份；Redis 不可用时退回本节点数据 | `model/perf_metric.go`、`pkg/perf_metrics/` |
