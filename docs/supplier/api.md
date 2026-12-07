# 供应商入驻 API

控制台接口沿用现有 Bearer 会话与个人访问令牌鉴权。成功返回 HTTP 200，响应体为 `{"success":true,"message":"","data":…}`。自身资料与申请接口分别要求个人令牌的 `profile:read` 或 `profile:write`。站方接口要求管理员身份和 Casbin 的 `supplier:read` 或 `supplier:write`，同名权限也是个人令牌的 scope。超级管理员默认拥有这两个权限，普通管理员需要显式授权。

| 方法 | 路径 | 请求及返回 |
| --- | --- | --- |
| POST | `/api/supplier/apply` | 普通用户提交 `display_name`、`contact` 和可选的 `application_note`，返回申请。 |
| GET | `/api/supplier/application` | 返回本人申请、当前状态和审核意见。暂无申请时返回 404。 |
| GET | `/api/supplier/self` | 返回本人的供应商记录，以及 `effective_ratio_min`、`effective_ratio_max` 和 `profile`。暂停时仍可读取。 |
| PUT | `/api/supplier/profile` | 部分更新，允许 `display_name`、`description`、`icon`、`tags`。返回更新后的资料。 |
| GET | `/api/admin/suppliers` | 可选 `status`、`p`、`page_size`，按 ID 降序，返回 `data: {page, page_size, total, items}`。页数从 1 开始，每页最多 100 条。 |
| GET | `/api/admin/suppliers/:id` | 返回指定供应商记录。 |
| POST | `/api/admin/suppliers/:id/approve` | 可选 `group_name`、`commission_bps`、`ratio_min`、`ratio_max`、`review_note`。返回审核后的记录。 |
| POST | `/api/admin/suppliers/:id/reject` | 必填 `review_note`，返回拒绝后的记录。 |
| POST | `/api/admin/suppliers/:id/suspend` | 返回暂停后的记录。 |
| POST | `/api/admin/suppliers/:id/resume` | 返回恢复后的记录。 |
| PUT | `/api/admin/suppliers/:id` | 部分更新 `commission_bps`、`ratio_min`、`ratio_max`、`review_note`，返回更新后的记录。 |

状态为 `pending`、`active`、`suspended`、`rejected`。拒绝后重新申请复用原 ID。审核通过前 `group_name` 为 `null`，通过时默认 `sup-<id>`。自定义分组由 1～64 个 ASCII 字母、数字、下划线或连字符组成，首字符为字母或数字，`auto` 保留。抽成为 0～10000 的整数万分比。倍率必须为正数，下限不得大于上限。更新时省略的字段维持原值，倍率显式传 `null` 恢复对应的全局设置。审核意见和联系方式只通过站方及本人鉴权的接口返回。市场资料中的显示名取自 `profile.display_name`。

| HTTP | 错误码 | 条件 |
| --- | --- | --- |
| 400 | `SUPPLIER_INVALID` | 参数无效，包括资料请求中的 `id`、`group_name`、`sort` 或 `hidden`。 |
| 401 | 现有控制台鉴权错误码 | 缺少有效凭据、会话过期或撤销。 |
| 403 | `SUPPLIER_FORBIDDEN` 或现有鉴权错误 | 无供应商身份、账号或令牌权限不足、入驻关闭，或暂停期间尝试供应商写操作。 |
| 404 | `SUPPLIER_NOT_FOUND` | 记录不存在。 |
| 409 | `SUPPLIER_CONFLICT` | 重复申请、状态不允许当前操作，或分组名已存在。 |
| 500 | `SUPPLIER_INTERNAL_ERROR` | 持久化或加载失败。 |

## 所有权约定

后续路由通过 `middleware.SupplierAuth(false)` 或 `middleware.SupplierAuth(true)` 接入完整中间件链。处理器使用 `middleware.CurrentSupplier(c)` 获取服务器从登录用户查出的 `ID`、`GroupName`、`Status`。写入以该 ID 或分组作为查询约束，处理器的请求结构不接受供应商 ID 或分组作为所有权来源。并发暂停时，写事务应在行锁下再次确认状态为 `active`，如 T27 的资料更新。AdminAuth 对站方写操作自动记审计日志。

## 全局配置与并发

`GET /api/option/` 与 `PUT /api/option/` 读取和保存 `supplier_setting.onboarding`。该选项的值是 JSON 对象字符串，包含 `applications_enabled`、`default_commission_bps`、`ratio_min`、`ratio_max`，依次默认 `true`、`2000`、`0.001`、`3`。保存完整对象可保留自定义值，省略字段使用默认值。已批准记录的抽成取通过时的默认值或显式设定值。

站方整份更新 `GroupRatio`、`UserUsableGroups`、`AutoGroups` 或 `supplier_setting.profiles` 时，可在现有选项请求中携带字符串 `expected_value`，值为上次读取的选项原文。版本冲突返回 HTTP 409 和 `SUPPLIER_OPTION_CHANGED`。重读后把本次修改重新合并再提交。旧客户端省略 `expected_value` 时，服务器保留请求遗漏的已入驻分组条目。无版本的资料写入对已入驻分组只应用站方字段 `sort` 和 `hidden`。站方改该分组的其他资料字段时，需提交 `expected_value`。

## 路由约定

`service.supplierDisabled(c, modelName, group)` 是按请求排除分组的入口，后续用户拉黑过滤可在这里加入。暂停集合由 `model.SupplierGroupSuspended(group)` 提供原子快照。固定分组、自动分组和亲和选择经过该过滤，显式渠道绑定另外核对渠道分组。暂停后本节点在写接口返回前发布快照，其他节点走现有选项同步通知及周期刷新。刷新失败时继续使用上次成功加载的快照。已有上游任务由后台轮询继续收尾。

## 供应商请求明细与统计

以下接口允许已启用或暂停的供应商读取，个人访问令牌需要 `profile:read`。查询范围从登录账号对应的供应商取出。T28 接入前，日志分组和渠道当前唯一分组均须与供应商分组一致。渠道已删除、改组或同时属于多个分组时，对应记录暂不显示。分开的日志库用于读日志，主库用于确认渠道归属和读取当前渠道名称。

两个接口都必填 `start_timestamp` 和 `end_timestamp`，使用 Unix 秒，起点包含、终点排除，最多跨 31 天。无效参数返回 HTTP 400 和 `SUPPLIER_INVALID`。

| 方法 | 路径 | 查询及响应 |
| --- | --- | --- |
| GET | `/api/supplier/logs` | 可选 `model_name`、`channel_id`、`user_id`、`request_id`，均为精确匹配。默认返回消费和错误日志，传 `include_refunds=true` 可包含退款。使用 `p`、`page_size` 分页，每页最多 100 条，返回 `data: {page, page_size, total, items}`。时间较新的记录排在前面。 |
| GET | `/api/supplier/stats` | 按 UTC 日期、模型汇总，返回 `data: {items}`。相同查询的统计结果按节点缓存一分钟，读取时重新校验渠道归属。 |

明细行包含 `created_at`、`request_id`、`user_id`、`model_name`、`prompt_tokens`、`completion_tokens`、`quota`、`use_time`、`is_stream`、`type`、`channel_id`、`channel_name` 和 `other`。`type` 的值为消费 2、错误 5、退款 6。`use_time` 沿用日志的秒单位。`other` 只可能包含数值型 `cache_tokens`、`cache_creation_tokens`，零值省略。

统计行包含 `day`（UTC 午夜的 Unix 秒）、`model_name`、`request_count`、`success_count`、`prompt_tokens`、`completion_tokens`、`quota`、`success_rate`、`avg_use_time`（秒）和 `revenue`。统计按消费和错误日志行计数，消费行算成功，退款不参与统计。同一请求如留下多条消费或错误日志，会逐行计数。收入暂为 `null`，由 T30 汇总表后续接入。

## 供应商定价

| 方法 | 路径 | 请求及返回 |
| --- | --- | --- |
| GET | `/api/supplier/pricing` | 返回当前分组有启用渠道及基准价的模型。每项含目录模型名 `model_name`、计费键 `billing_model_name`、`base_price`、`model_ratio`（未设置时为 `null`）、`current_ratio`、`ratio_min`、`ratio_max` 和 `user_price`。 |
| PUT | `/api/supplier/pricing` | 提交 `{"ratios":{"model-a":0.5,"model-b":null}}`。模型名及其计费键均可使用，同一批中不能同时传入指向同一个计费键的不同名字。传 `null` 删除独立倍率。暂停时返回 403。 |
| GET | `/api/supplier/pricing/history` | 返回自己的改价记录，支持 `p`、`page_size`，按 ID 倒序。 |
| GET | `/api/admin/suppliers/pricing/history` | 需要 `supplier:read`，按同样格式查询所有供应商记录。 |

供应商接口使用 `profile:read` 或 `profile:write`。报价沿用市场接口的基准价结构和有效倍率，`user_price` 为 `{base, ratio}`。表达式由实际请求决定命中分支。此报价按未配置用户专属倍率的用户计算，有专属倍率的用户沿用现有市场和计价优先级。若移除独立倍率，则分组倍率重新生效。越界时返回 HTTP 400、`SUPPLIER_INVALID`、对应的 `model`、`reason: "ratio_out_of_bounds"` 和上下限，数据库中的整批价格及历史保持原样。不可编辑模型和同一计费键重复出现分别返回 `model_not_available` 和 `duplicate_billing_model`。

历史包含 `supplier_id`、`group_name`、`model`、`old_ratio`、`new_ratio`、`actor_id`、`actor_type`、`created_at`、`ip`。倍率字段为 `null` 表示没有单独设置。成功的改价和相应历史在同一事务内提交，重复设置相同值不增加记录。

站方仍通过 `PUT /api/option/` 保存 `group_ratio_setting.group_model_ratio`，并提交从 `GET /api/option/` 读到的原始选项字符串 `expected_value`。服务端在事务内合并不同模型的并发修改。若同一模型的修改发生冲突，返回 HTTP 409 和 `SUPPLIER_OPTION_CHANGED`，站方须重新读取并确认。站方停用单独倍率或设置零倍率仍沿用原校验规则。提交后本节点发布完整倍率快照，其他节点通过选项变更通知或周期同步更新。

## 供应商用户拉黑

| 方法 | 路径 | 请求及返回 |
| --- | --- | --- |
| GET | `/api/supplier/user-blocks` | 查看本供应商的拉黑名单。暂停时可读取，个人令牌需要 `profile:read`。 |
| POST | `/api/supplier/user-blocks` | 接受正整数 `user_id` 和可选 `reason`（最多 4096 字节）。仅 active 状态可写，个人令牌需要 `profile:write`。 |
| DELETE | `/api/supplier/user-blocks/:user_id` | 解除本供应商的拉黑。仅 active 状态可写，个人令牌需要 `profile:write`。 |
| GET | `/api/admin/suppliers/:id/user-blocks` | 站方查看指定供应商的拉黑名单，需要 `supplier:read`。 |
| DELETE | `/api/admin/suppliers/:id/user-blocks/:user_id` | 站方代为解除，需要 `supplier:write`。 |

列表与供应商列表使用相同分页格式，按 `user_id` 降序，条目包含 `supplier_id`、`user_id`、`reason`、`created_at`。新增时不查询目标用户。任意正整数 ID 都按相同规则保存，若该 ID 之后分配给新账号，规则也会生效。重复拉黑保留初次填写的原因和创建时间。解除不存在的记录也成功。

全局选项 `supplier_setting.onboarding` 的 `max_blocked_users` 默认值为 `10000`，可设置为正整数。达到额度后新增返回 HTTP 409 和 `SUPPLIER_USER_BLOCK_LIMIT`。降低额度会保留已有条目。

本节点在管理写入返回前更新路由缓存，其他节点随 `SYNC_FREQUENCY`（默认 60 秒）的选项同步周期重载。被排除的候选使用与账号关闭供应商相同的选路语义和错误。

## 供应商渠道

渠道接口沿用本人资料的令牌权限。读取要求 `profile:read`，允许暂停的供应商读取。新建、编辑、删除、测试和启停要求 `profile:write`，且供应商状态必须为 `active`。找不到当前供应商名下的指定渠道时返回 404。

| 方法 | 路径 | 请求及返回 |
| --- | --- | --- |
| GET | `/api/supplier/channels` | 按渠道 ID 降序分页，支持 `p` 和 `page_size`。 |
| POST | `/api/supplier/channels` | 新建停用渠道，返回所建渠道。名称、类型、地址、密钥、模型列表必填。 |
| GET、PUT、DELETE | `/api/supplier/channels/:id` | 获取、部分更新、删除。 |
| POST | `/api/supplier/channels/:id/test` | 发送实际探测请求。可选 `model` 默认为第一个模型。 |
| POST | `/api/supplier/channels/:id/enable` | 对当前配置发起实际探测，成功后启用。可选 `model`。 |
| POST | `/api/supplier/channels/:id/disable` | 停用渠道。 |
| GET | `/api/supplier/channels/:id/models` | 使用已保存的地址和密钥获取上游模型 ID。 |

写入字段允许 `name`、`type`、`base_url`、`key`、`models`（逗号分隔）、`model_mapping`（JSON 对象字符串）、`response_header_timeout`、`attempt_timeout`（秒）、`priority`、`weight`。其他字段返回 400。省略密钥时保留原值。修改地址、密钥或类型后须重新启用。站方渠道响应增加 `supplier_id`、`supplier_display_name`。站方停用会置位 `supplier_admin_disabled`。站方解除停用后，供应商仍须调用启用接口通过探测。

全局选项 `supplier_setting.channels` 接受 JSON 对象字符串。默认 `max_channels: 50`、`writes_per_minute: 30`、`types: [1, 14, 24]`（OpenAI、Anthropic、Gemini）、`allow_http: false`、`exempt_hosts: []`。豁免名单按主机精确匹配，仅豁免 IP 地址限制。超过写入限额返回 429 和 `SUPPLIER_RATE_LIMITED`。渠道满额、探测后配置变化及站方停用返回 409。上游失败返回 502 和 `SUPPLIER_UPSTREAM_FAILED`，探测的 `detail` 仅包含受控错误摘要。

供应商写入在两秒窗口内合并发送渠道同步通知。应用节点通过现有的渠道同步任务重载，禁用和删除时写入节点先移除本地选路项。重载查询失败时保留上一次成功加载的快照并重试。

## 收入结算与提现

供应商财务读取使用 `profile:read`，写入使用 `profile:write`。供应商 ID 取自登录身份。暂停的供应商仍可查看财务记录、更新收款信息和申请提现。站方路由沿用 `supplier:read`、`supplier:write`。列表沿用第 1 节的分页结构。

| 方法 | 路径 | 请求及返回 |
| --- | --- | --- |
| GET | `/api/supplier/balance` | 返回 `available_quota`、`frozen_quota`、`debt_quota`。退款或负调整造成的欠额由未来收入抵扣。 |
| GET | `/api/supplier/usage/daily` | 可用 `start_date`、`end_date`（含两端，`YYYY-MM-DD`）、`channel_id` 和 `model` 筛选。返回日汇总，`requests` 包含 `own_requests`，`paid_quota` 和 `refund_quota` 排除本人对应额度。 |
| GET | `/api/supplier/settlements` | 返回本人周账单，按周倒序。 |
| GET | `/api/supplier/settlements/:id` | 返回 `settlement`、`daily`、`adjustments`。他人账单返回 404。 |
| GET | `/api/supplier/withdrawals` | 返回本人提现记录，包含申请时的收款信息。 |
| POST | `/api/supplier/withdrawals` | 请求体包含正整数 `quota`，请求头 `Idempotency-Key` 必填，限 1–64 个 ASCII 字母、数字、下划线或连字符。首次申请冻结额度。相同键和额度返回原申请。 |
| GET、PUT | `/api/supplier/payout` | 读取或以 `{"info":"…"}` 保存本人明文收款信息。空字符串清除当前信息。成功提交的提现保留申请时的收款信息副本。 |
| GET | `/api/admin/suppliers/settlements` | 返回所有账单，可按 `supplier_id` 筛选。 |
| GET | `/api/admin/suppliers/settlements/:id` | 返回账单详情。 |
| GET | `/api/admin/suppliers/withdrawals` | 返回所有提现，可按 `supplier_id` 筛选。 |
| GET | `/api/admin/suppliers/:id/payout` | 读取指定供应商的收款信息。 |
| POST | `/api/admin/suppliers/withdrawals/:id/paid` | 线下打款后提交 `transfer_number` 和 `note`，状态变为 `paid`。 |
| POST | `/api/admin/suppliers/withdrawals/:id/reject` | 提交 `note`，状态变为 `rejected` 并退还冻结额度。 |
| POST | `/api/admin/suppliers/:id/adjustments` | 请求体包含非零整数 `quota` 和 `reason`。使用 `Idempotency-Key` 请求头，调整立即进入账本。 |
| POST | `/api/admin/suppliers/usage/recalculate` | 请求体包含 `date`，格式 `YYYY-MM-DD`。只允许重算已结束且未出账的日期。 |

提现余额不足、未保存收款信息、幂等键对应不同参数、重复处理状态冲突、重算已结算日期返回 HTTP 409 和 `SUPPLIER_CONFLICT`。有已入驻供应商时，停用消费日志返回 HTTP 409 和 `SUPPLIER_CONSUME_LOGS_REQUIRED`。供应商审核通过和恢复前也检查消费日志开关。

所有财务字段都使用整数额度。每个日汇总维度按 `(paid_quota - refund_quota) × (10000 - commission_bps) / 10000` 向零取整，按周合计。显示美元基准值时用额度除以 `QuotaPerUnit`，其他显示单位沿用站点货币配置。后台用 `Asia/Shanghai` 的日历，周一开始，周结束后经过七个完整日历日出账。迟到日志在下个未结算周生成调整项，原账单保持原金额。

汇总从 `LOG_DB` 读取，支持独立 PostgreSQL 日志库。消费和普通任务退款按日志分组归属。没有分组的 Midjourney 退款查渠道当前归属，只有单分组且属于供应商的渠道才归集。SQL 日志清理保留尚未汇总日期的日志，以及尚未出账或尚未入汇总的财务日志。当前结算任务不支持 ClickHouse 日志库。
