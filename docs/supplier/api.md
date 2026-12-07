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
