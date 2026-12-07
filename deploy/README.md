# 三节点 PostgreSQL / Redis 部署

示例拓扑为「客户端 → Nginx → gateway-a、gateway-b、gateway-c → 共用 PostgreSQL 和 Redis」。三个网关都接业务请求，只有 A 承担主节点职责。数据库是账务事实来源。Redis 用于共享缓存和限流，限流启用时所有节点须连接同一 Redis 数据库。网关无需共享会话文件，但每个节点有独立持久化暂存卷。单机示例把代理和直连诊断端口绑定到回环地址，数据库和 Redis 不发布宿主机端口。

## 单机模拟

在发布提交的干净检出根目录运行以下命令。将第一行的地址换成对外公开的对应源码地址。生成文件只存于本地，权限为 0600，勿提交。数据库和 Redis 密码使用十六进制以便安全嵌入 URL。

```sh
SOURCE_CODE_URL=https://github.com/woaijing/new-api
(
  umask 077
  {
    printf 'BUILD_COMMIT=%s\nSOURCE_CODE_URL=%s\n' "$(git rev-parse HEAD)" "$SOURCE_CODE_URL"
    for name in SESSION_SECRET CRYPTO_SECRET POSTGRES_PASSWORD REDIS_PASSWORD; do
      printf '%s=%s\n' "$name" "$(openssl rand -hex 32)"
    done
  } > deploy/.env
)
dc() { docker compose --env-file deploy/.env -f deploy/compose.yml "$@"; }
dc config --quiet
dc build gateway-a
dc up -d
dc ps
curl -fsS http://127.0.0.1:8080/api/status
```

直连 A/B/C 分别用 13001/13002/13003。首启由 A 完成迁移后再启动 B/C。对外开放前在私网完成初始化并设置管理员凭据。可用 `dc down` 停止模拟并保留命名卷。PostgreSQL 18 的卷挂载在 `/var/lib/postgresql`，已有旧版本数据应先按数据库升级流程迁移。切换环境文件中的数据库密码不会修改已初始化的数据库账户。

## 多机

1. 在构建机从同一发布提交构建一个镜像，向各主机分发同一不可变镜像摘要。PostgreSQL 提供单写入口，Redis 提供单一可写 endpoint，私网开启访问控制、备份和恢复监控。远端 PostgreSQL URL 使用 `sslmode=verify-full` 和受信任 CA，跨主机 Redis 用 TLS 的 `rediss://`。认证密钥全节点一致。
2. 每台主机运行一个网关。将下表的网关环境变量放入本机受限环境文件，将该节点的持久磁盘挂到 `/data`。先启动唯一主节点，确认迁移和状态，再启动其他节点。禁止让两个主机同时写入同一路径的暂存目录。主机永久失效时，先确认旧进程已停，再在新主机挂载该节点卷处理待回放文件。
3. 代理配置沿用 [nginx.conf](nginx.conf) 的转发设置，将 upstream 服务名、端口和 resolver 替换为私网地址和 DNS。仅允许代理访问节点监听端口。生产在代理终止 TLS，配置受信任的代理地址和安全会话 Cookie。使用代理健康探测及摘除能力，滚动重启前先摘除节点并等待存量流结束。故障节点上的 SSE 和 WebSocket 由客户端重连。该示例只有一个代理、一个数据库和一个 Redis。生产入口冗余及数据库、Redis 切换依赖各自的高可用设施。
4. 代理每路活跃 SSE/WS 约占两个 socket，6 万路至少需要 12 万个代理文件描述符，另留空闲与控制连接余量。核对单 worker、进程及宿主机上限，生产可从整个入口累计 16 万以上的文件描述符预算起测。避免在请求已发送后重试 POST，以免重复计费。

例如使用平台准备好的 `/srv/gateway/data`、`/etc/gateway/node.env` 和私网绑定地址部署单节点。环境文件内设置角色及共享连接。

```sh
docker run -d --name gateway --restart unless-stopped --stop-timeout 130 \
  --env-file /etc/gateway/node.env -v /srv/gateway/data:/data \
  -p "${PRIVATE_BIND_IP}:3000:3000" "$GATEWAY_IMAGE"
```

网关容器配置 `HTTP_PROXY` 或 `HTTPS_PROXY` 时，须在容器的 `NO_PROXY` 中加入 `127.0.0.1,localhost`，并保留已有豁免。健康检查访问容器自身的 `127.0.0.1:3000`，缺少豁免会经由代理并可能使节点被判为不健康。

## 升级顺序

先备份主库和独立日志库。从代理摘除网关并等待存量请求结束，停止旧进程。先用新镜像启动唯一的主节点。Compose 示例执行以下命令，多机部署在各自宿主机按同样顺序操作。Shell 中已导出的 `BUILD_COMMIT` 优先于 `deploy/.env`。升级时先将文件中的值和当前 Shell 的导出值都更新为目标发布提交，构建后从状态接口核对提交号。

```sh
export BUILD_COMMIT="$(git rev-parse HEAD)"
dc stop nginx gateway-b gateway-c gateway-a
dc build gateway-a
dc up -d --wait gateway-a
curl -fsS http://127.0.0.1:13001/api/status |
  jq -e --arg commit "$BUILD_COMMIT" '.data.commit == $commit'
dc logs --tail 100 gateway-a
psql "$PG_DSN" -X -v ON_ERROR_STOP=1 -c 'SELECT supplier_id, supplier_admin_disabled, supplier_revision FROM channels LIMIT 0'
psql "$LOG_PG_DSN" -X -v ON_ERROR_STOP=1 -c 'SELECT supplier_settled FROM logs LIMIT 0'
```

`PG_DSN` 和 `LOG_PG_DSN` 是从执行端可访问的主库与实际日志库地址。同库时用同一个地址。确认状态接口返回目标提交，日志没有迁移失败，且查询能读到新列。主节点健康检查在启动迁移成功后才可通过。从节点跳过迁移，提前接入旧模式的渠道写入会回滚。任一门禁失败时保持从节点和代理停止。门禁通过后，执行：

```sh
dc up -d --wait gateway-b gateway-c
dc up -d --wait nginx
```

确认三个节点的提交一致，再恢复代理流量。完整隔离库复验见 [SV25](server-checklist.md#sv25-升级顺序与迁移门禁)。

## 节点职责

| 职责 | 节点 | 依据 |
|---|---|---|
| 主库迁移、默认初始化及独立日志库迁移 | 唯一主节点 | `model/main.go` 的 `InitDB`、`InitLogDB`，`main.go` 的选项迁移 |
| 内建角色初始化 | 主节点写入，所有节点加载并更新 | `service/authz/enforcer.go`、`main.go` |
| 定时渠道测试、余额查询、上游模型更新、异步任务轮询 | 主节点，系统任务另有数据库租约去重 | `controller/system_task_handlers.go` 注册，`service/system_task.go` 的 `StartSystemTaskRunner` |
| Codex、插件凭据刷新、订阅重置、认证工件清理 | 主节点，按独立角色检查执行 | `service/codex_credential_refresh_task.go`、`service/provider_plugin_scheduled.go`、`service/subscription_reset_task.go`、`service/auth_cleanup.go` |
| 插件计划执行与计划钩子恢复 | 主节点 | `service/provider_plugin.go`、`service/provider_plugin_scheduled.go`、`model/channel.go` |
| 配置同步、渠道缓存、实例上报、日志和统计队列、供应商快照 | 每节点 | `main.go`、`service/node_sync.go`、`service/system_instance.go`、`model/utils.go` |
| ClickHouse 日志表设置 | 主节点，且启用日志批写 | `model/log_writer.go` |

A 失效后 B/C 可继续转发。需要接管后台职责时，确认 A 不再运行，再将一台 follower 设置成 master 并重启。角色没有自动选举。

## 网关参数

| 参数 | 代码默认 | 部署值与用途 |
|---|---|---|
| `BUILD_COMMIT` | Docker 构建未传时为空 | 完整发布提交号，写入二进制 |
| `SOURCE_CODE_URL` | 空 | 必填，匿名可下载对应源码 |
| `NODE_TYPE` | 空，判为 master | 唯一一台填 master，其余填 slave。仅区分精确字符串 slave |
| `SESSION_SECRET` / `CRYPTO_SECRET` | 前者取进程默认值，后者回退到前者 | 各自生成并在所有节点共享。后者也用于 HMAC 缓存键 |
| `SESSION_COOKIE_SECURE` / `SESSION_COOKIE_TRUSTED_URL` | 未设置时普通 Cookie / 空 | 外网填 true 和实际 HTTPS origin，多值按逗号分隔 |
| `TRUSTED_PROXIES` | 空时信任回环、RFC 1918 和 ULA | 多机填明确代理 IP 或 CIDR，以实现正确客户端 IP 和限流归属 |
| `SQL_DSN` / `LOG_SQL_DSN` | SQLite / 复用主库 | 使用 PostgreSQL URL。第一期日志同库，后者留空 |
| `SQL_MAX_OPEN_CONNS` / `SQL_MAX_IDLE_CONNS` / `SQL_MAX_LIFETIME` | 1000 / 100 / 60 秒 | 从 24 / 8 / 60 起测，每个独立数据库池分别计算 |
| `REDIS_CONN_STRING` / `REDIS_POOL_SIZE` | 空即关闭 / 10 | 共享 Redis URL / 10 起测，根据池等待调节。健康探针另有池 |
| `SYNC_FREQUENCY` / `MEMORY_CACHE_ENABLED` | 60 秒 / false | 60 秒，使用 Redis 时内存渠道缓存强制开启 |
| `CHANNEL_UPDATE_FREQUENCY` / `CHANNEL_UPSTREAM_MODEL_UPDATE_TASK_ENABLED` | 0 分钟 / true | 默认保持。仅在需要定时余额查询时指定正数分钟 |
| `SHUTDOWN_TIMEOUT_SECONDS` | 120 秒 | 保持 120，容器终止宽限 130 秒 |
| `DEBUG` | false | 平时关闭。隔离实例短时诊断使用 true，限制日志访问 |
| `LOG_WRITER_BATCH_ENABLED` | true | 保持，设 false 切为同步写 |
| `LOG_WRITER_QUEUE_CAPACITY` / `LOG_WRITER_BATCH_SIZE` | 12000 / 250 | 保持，容量下限 1、批大小 1–500 |
| `LOG_WRITER_FLUSH_MS` / `LOG_WRITER_WORKERS` | 250 / 2 | 保持，间隔限制 1–60000 ms，worker 受 1–64 及容量限制 |
| `LOG_WRITER_SPOOL_DIR` | 日志目录下 relay-spool | 容器设 /data/logs/relay-spool，隔离各节点且保留重启后的文件 |
| `BATCH_UPDATE_ENABLED` / `BATCH_UPDATE_INTERVAL` | true / 5 秒 | 保持。仅聚合统计字段，余额仍同步更新。暂存目录由 `--log-dir` 决定，默认容器中 /data/logs |
| `SUPPLIER_STATS_REFRESH_SECONDS` / `SUPPLIER_STATS_WINDOW_MINUTES` | 30 / 60 | 保持，按分钟窗口计算快照。最大值分别为 3600 / 1440 |
| `ROUTE_MIN_SAMPLES` / `ROUTE_MIN_SUCCESS_RATE` | 20 / 0.9 | 保持，筛除样本过少或成功率不足的成绩 |
| `ROUTE_TIE_RATIO` / `ROUTE_PRICE_WEIGHT` / `ROUTE_SPEED_WEIGHT` | 0.1 / 0.5 / 0.5 | 保持，控制近似并列和均衡策略权重 |
| `REDIS_OPERATION_TIMEOUT_MS` / `REDIS_REQUEST_BUDGET_MS` | 20 / 40 | 保持，单次客户端操作与支持共享预算的请求上下文 |
| `REDIS_FAILURE_THRESHOLD` | 3 | 保持，连续故障触发熔断 |
| `REDIS_PROBE_INITIAL_MS` / `REDIS_PROBE_MAX_MS` / `REDIS_PROBE_SUCCESSES` | 1000 / 30000 / 2 | 保持，探针退避与恢复阈值 |
| `REDIS_AUTH_DB_RATE` / `REDIS_AUTH_DB_BURST` / `REDIS_AUTH_DB_CONCURRENCY` / `REDIS_AUTH_DB_TIMEOUT_MS` | 50 / 8 / 8 / 100 | 保持，逐节点约束冷鉴权回源 |
| `REDIS_AUTH_TOKEN_ENTRIES` / `REDIS_AUTH_TOKEN_BYTES` / `REDIS_AUTH_USER_ENTRIES` / `REDIS_AUTH_USER_BYTES` | 2000000 / 1073741824 / 1000000 / 536870912 | 每节点分片缓存上限，按实例内存和热点分布实测 |
| `REDIS_BALANCE_DB_RATE` / `REDIS_BALANCE_DB_BURST` / `REDIS_BALANCE_DB_CONCURRENCY` | 100 / 16 / 16 | 保持，逐节点约束余额回源 |

Compose 中 `POSTGRES_PASSWORD`、`REDIS_PASSWORD` 由镜像和 Compose 消费。PostgreSQL 容器的 `POSTGRES_USER`、`POSTGRES_DB` 固定 gateway，Redis 的 `REDISCLI_AUTH` 供健康检查。均不是网关读取的独立配置。T15b 合入后补充新增参数。

挂载的日志和用量统计目录必须支持同目录硬链接。在每个持久卷用服务用户执行以下探测。

```sh
dc exec gateway-a sh -ec 'cd /data/logs && p=$(mktemp ./link-check.XXXXXX) && trap "rm -f \"$p\" \"$p.link\"" EXIT && ln "$p" "$p.link"'
```

## 变更何时生效

| 数据 | 机制 | 健康条件下的等待 |
|---|---|---|
| 渠道及启用状态 | 本机更新或失效后提升 Channels 主题版本，其他节点轮询、重建内存；定期全量同步 | 通常 3 秒加重载耗时，定期回退为 60 秒加重载耗时 |
| 模型配置、倍率、供应商资料 | model/options 写入提升 Models 或 Options 主题，重载选项及失效定价缓存；定价快照还会在访问时按 1 分钟刷新 | 通常 3 秒加重载、下一次访问构建快照。选项有 60 秒周期兜底。浏览器应单独按页面缓存观察 |
| 用户供应商开关 | 写用户 setting 后发布用户缓存，本机失效，共享 Redis 刷新。已建 WS 每轮重新检查锁定供应商 | 健康 Redis 可在下次读取看到更新，已有本地快照或降级按最多 60 秒 TTL 验证 |
| 密钥路由策略 | 更新 DB 前失效 token 缓存并置 fence，本地失效，其他节点从 Redis 或数据库刷新 | 正常新请求刷新后生效，退化进程快照最多 60 秒 TTL |
| 供应商统计 | 各节点从小时桶与 Redis 活跃桶周期建快照；失败保留旧值 | 默认每 30 秒尝试，单次预算 20 秒。双源故障期间无有限上界 |

上述是健康调度和缓存 TTL 估算。数据库无法重载或发布失败时应看主题修订、错误字段和账号实测；配置变更没有跨故障硬时限。问题 16(b) 仍可能在 Lua 扣减后、数据库提交前因缓存过期和并发重载读到旧余额。问题 44 仍可能在数据库故障时出现成功转发但同步余额持久化失败，待 T19 修复和回归。

## 容量起算

- 1 亿/天折合平均约 1157 req/s。以 3000 req/s 作为峰值验收；若持续全天则 2.592 亿请求/天。以平均每个活跃请求 20 秒计算，峰值约 6 万条在途连接。
- T14 普通钱包每请求 2 条同步余额 UPDATE，约 6000/s。预扣或跨供应商补扣再结算场景为 4 条，约 12000/s。若后者占比 p，余额 UPDATE/s 为 `6000 × (1+p)`。统计、日志、缓存回源、订阅事务和事务控制另计。同账户行锁和存储 WAL 延迟应独立测量。
- Redis 先按每请求 2–4 个余额 EVAL、约 2 个热鉴权读取、约 2–6 个限流命令作估算，合计约 1.8–3.6 万命令/s，回源和重试另计。若采样写共享 Redis，每样本最多再计 8 个数据命令加 MULTI/EXEC，满采样约增加 3 万命令/s；EVAL 内部命令、采样比例和桶扫描用 INFO commandstats、SLOWLOG 和实际网络速率校正。操作数与往返数应分别记录。
- 成功一请求一条消费日志时约 1 亿行/日，全天峰值 2.592 亿。按堆表及索引合计每行 1 KiB 示例，分别约 95/247 GiB 每天。应按真实 `pg_total_relation_size` 增量校正，重试错误日志、WAL、备份和复制空间另计。250 条满批时峰值约 12 次 INSERT/s，定时小批随节点和 worker 数增多。
- 服务器起测用 4 个 8 vCPU/16 GiB 网关。失去任一节点后余下三台每台需完成 1000 req/s 和约 2 万在途，实测达不到则增节点。主库起测 16–32 vCPU、64–128 GiB、专用低延迟 NVMe，容量按保留期推算。Redis 先以 4–8 vCPU、16–32 GiB 测试共享端点，核对热点、每键内存、淘汰和持久化延迟。三节点示例 SQL 连接上限 72，四节点为 96，另留管理、复制、独立日志库连接和池等待余量。4 核 7.7 GiB 测试机只用于单节点基线。

## logs 保留方案

第一期按待定事项 11 与主库同一 PostgreSQL。建议从 7 天在线保留加受控归档评估，30 天需约 2.8 TiB（平均流量、1 KiB/行示例，未含运维空间）。建议单独迁移采用 PostgreSQL 对 `created_at` 的 UTC 日范围分区，提前建未来分区，监控漏建与默认分区，归档校验后 detach/drop 过期分区。上线前验证 GORM 主键/自增、分区键纳入唯一约束、查询及去重语义、迁移幂等、权限和恢复。现有表仍按当前结构运行，现有批删仅适合过渡窗口，应限速并观察 WAL、复制延迟与 vacuum。分库后用 `LOG_SQL_DSN` 单独运行容量、停机和回放测试。ClickHouse 现有去重窗口外无永久去重保证。

## 发布合规

必须设置 `SOURCE_CODE_URL` 并在构建时提供 `BUILD_COMMIT`。缺失导致本部署无法按约定向网络用户提供可核验的对应源码，不满足 AGPLv3 第 13 条的交付要求。发布提交应能匿名下载完整对应源码，包括构建所需脚本。镜像沿用根 Dockerfile，保留 `/licenses/LICENSE`、`/licenses/NOTICE`、`/licenses/THIRD-PARTY-LICENSES.md`。上线前按 [服务器验证清单](server-checklist.md) 核对。
