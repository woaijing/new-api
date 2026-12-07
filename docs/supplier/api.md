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
