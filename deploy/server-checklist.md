# 服务器验证清单

在经授权的隔离预发布环境执行，代理、PostgreSQL 和 Redis 均归此环境独占。先记录镜像摘要、提交、节点角色、磁盘类型和依赖版本。压测使用可计数、可返回固定响应的测试上游，禁用外部收费上游与自动扩容干扰。负载机与被测服务分离。保存脱敏后的 SQL、时间戳、请求 ID、HTTP 状态、日志、容器事件及样本，凭据仅存放在受限会话或文件中。

以下命令在发布检出根目录的 Bash 会话执行。沿用 README 的 `dc` 函数。定义 A/B/C 为直连 URL，SITE 为代理 URL，WS_BASE 为对应 ws/wss URL，PG_DSN/LOG_PG_DSN/REDIS_URL 为服务器可访问的隔离实例连接地址，同库时两个 PostgreSQL URL 相同。专用回归数据库单独由测试使用，`TEST_POSTGRES_DSN` 与 `TEST_PERF_POSTGRES_DSN` 指向该库，`TEST_HOTPATH_REDIS_ADDR` 指向可供测试清理的专用 Redis。业务验证库启用 `shared_preload_libraries=pg_stat_statements` 后启动 PostgreSQL，并执行 `psql "$PG_DSN" -c 'CREATE EXTENSION IF NOT EXISTS pg_stat_statements'`。收集累计差值，无需清空统计。

在控制台建固定计费的 OpenAI 兼容模型。准备足额钱包、有限额密钥、可开通和调整到期的订阅，以及两至三个可独立设置响应和计数的供应商。填写 MODEL、GROUP、VARIANT、SUPPLIER、USER_ID、TOKEN_ID、CHANNEL_ID、API_KEY、PRICE_KEY、BALANCED_KEY、PAT、HIDDEN_PAT、ROOT_COOKIE。PAT 属于同一测试用户，按接口授权，HIDDEN_PAT 仅缺少目标供应商权限。控制台 curl 使用对应浏览器的 Cookie jar 和用户 ID。以控制台导出的原始请求作为编辑、订阅开通及撤销夹具，逐个确认指向隔离数据。

```bash
umask 077
set -o pipefail
jq -nc --arg model "$MODEL" '{model:$model,messages:[{role:"user",content:"ping"}]}' > request.json
relay() {
  curl -sS --max-time 20 -D "$3.headers" -o "$3.json" -w '%{http_code} %{time_starttransfer} %{time_total}\n' \
    "$1/v1/chat/completions" -H "Authorization: Bearer $2" \
    -H 'Content-Type: application/json' --data-binary "@${4:-request.json}"
}
sqlcounts() {
  psql "$PG_DSN" -X -v ON_ERROR_STOP=1 -c 'SELECT queryid,calls,rows,query FROM pg_stat_statements WHERE dbid=(SELECT oid FROM pg_database WHERE datname=current_database()) ORDER BY queryid'
}
balances() {
  psql "$PG_DSN" -X -v ON_ERROR_STOP=1 -c "
   SELECT quota,used_quota,request_count FROM users WHERE id=$USER_ID;
   SELECT remain_quota,used_quota FROM tokens WHERE id=$TOKEN_ID;
   SELECT used_quota FROM channels WHERE id=$CHANNEL_ID;"
}
preference() {
  jq -nc --arg model "$MODEL" --arg group "$GROUP" --argjson enabled "$1" '{model:$model,group:$group,enabled:$enabled}' |
    curl -fsS -b "$USER_COOKIE" -H "New-Api-User: $USER_ID" -X PUT -H 'Content-Type: application/json' --data-binary @- "$A/api/user/supplier-preference" |
    jq -e '.success'
}
stats() {
  curl -fsS -G -H "Authorization: Bearer $2" --data-urlencode "model=$MODEL" "$1/api/pricing/supplier-stats"
}
```

## SV01 发布和许可证

**前置** 使用最终发布提交和公开对应源码。按 README 构建启动，另备一套未配置源码地址的隔离实例，用同一镜像通过 `docker run` 和测试环境文件启动，避免 Compose 的必填校验。

```bash
sh compliance/check.sh
commit=$(git rev-parse HEAD)
dc exec gateway-a sh -ec 'for f in LICENSE NOTICE THIRD-PARTY-LICENSES.md; do test -s /licenses/"$f"; done'
curl -fsS "$SITE/api/status" | jq -e --arg c "$commit" --arg s "$SOURCE_CODE_URL" '.success and .data.commit==$c and .data.source_url==$s and .data.upstream_url=="https://github.com/QuantumNous/new-api" and .data.license=="AGPL-3.0"'
git ls-remote --exit-code "$SOURCE_CODE_URL" | awk -v c="$commit" '$1==c{found=1} END{exit !found}'
curl -fsS -o /dev/null -w '%{http_code}\n' "$SITE/legal"
```

**通过** 命令均退出 0，匿名 /legal 返回 200，源码地址能匿名下载且提交一致。若采用归档，实际匿名下载检查完整源码。用桌面和窄屏浏览器访问 /legal、首页、关于、/pricing、登录、注册及控制台，分别启用站长自定义首页、页脚、关于页，保留署名原文和三个链接。缺源码实例显示未配置提示且入口指向说明。**失败留存** 构建日志、匿名响应、公开引用和截图。

## SV02 角色、代理和持久卷

**前置** 三节点正常启动，根管理员 Cookie 和 ROOT_ID 已设置，上游支持 SSE 与 Responses WS。

```bash
dc ps
dc exec nginx nginx -t
curl -fsS -b "$ROOT_COOKIE" -H "New-Api-User: $ROOT_ID" "$SITE/api/system-info/instances" | jq .
for n in gateway-a gateway-b gateway-c; do
  dc exec "$n" sh -ec 'cd /data/logs && p=$(mktemp ./link-check.XXXXXX) && trap "rm -f \"$p\" \"$p.link\"" EXIT && ln "$p" "$p.link"'
done
jq '.stream=true' request.json > stream.json
curl -fNsS "$SITE/v1/chat/completions" -H "Authorization: Bearer $API_KEY" -H 'Content-Type: application/json' --data-binary @stream.json
websocat -H="Authorization: Bearer $API_KEY" "$WS_BASE/v1/responses"
```

**通过** 实例表唯一 master，三节点在线并报告同步状态。SSE 逐块到达，WS 返回 101 且发送 `{"type":"response.create","model":"<MODEL>","input":"ping"}` 后有完成事件。三个节点的硬链接探测成功。**失败留存** nginx -t、容器健康、实例主题修订、升级响应、事件时间和卷文件系统。

## SV03 独立回归

**前置** 独占空 PostgreSQL 测试库，Redis 可清理，测试暂存目录位于同类型持久卷。正式前端产物已生成。

```bash
go build ./...
go test -p 1 -count=1 ./model/...
go test -race -p 1 -count=1 ./model -run '^Test(RelayLogWriterPostgres|QuotaBatchPostgres)$'
go test -race -count=1 ./service -run '^TestBillingSessionSubscriptionCache$/^200_concurrent_cold_checks$'
go test -race -count=1 ./relay/helper -run TestSupplierModelRatio
go test -race -count=1 ./middleware -run '^TestTokenAuthLegacyRouteStrategyCacheAndWarmSupplierSelection$'
go test -race -count=1 ./service -run 'Test(OrderSupplierGroups|SupplierRouting)'
go test -count=1 ./router -run '^TestAccessTokenRouteRulesCoverEveryDashboardRoute$'
go test -race -count=1 -v ./controller -run '^TestPricingSupplierQuotesAndStats$/^billing_model_variants$'
go test -v -count=1 ./e2e/hotpath
rg -n 'atomic.Pointer|RLock|ResolveGroupRatio' setting/ratio_setting/group_ratio.go types service/group.go
rg -n 'sync\.|Mutex|\.Update\(|\.Create\(' service/route_strategy.go service/group.go service/channel_select.go
rg -n 'Lock\(|func .*enqueue' model/usedata.go model/log_writer.go
git show 5dbeaa24a -- service/route_strategy.go service/group.go service/channel_select.go
git show 176d73854 -- controller/relay.go relay/helper/price.go service/tiered_settle.go
```

**通过** 测试实跑无 SKIP。日志 10000 行 40 INSERT、单坏行单隔离件且后续健康文件可回放，统计发布失败保留可重试文件，重放仅一次。200 并发冷订阅检查只 1 条 SQL，预热鉴权到选路零查询，后台增长小于 4 倍，倍率/选路/报价一致且新增状态不引入全局独占锁或 SQL 写入。若集成重写提交，按当前对应实现复核同样的读写和锁范围。**失败留存** 回归输出、SQL 分类、暂存/隔离件、涉及的源码行和版本。

## SV04 配置传播、重试与退款

**前置** A/B 直连预热，在被测模型上令低价供应商返回 429，另两个供应商记录命中。为同价、降价、涨价、订阅余额介于两价格及 T18 普通模型/变体倍率冲突准备独立夹具。用独立窗口先测无倍率再测有倍率。

```bash
sqlcounts > retry-before.txt
balances > retry-balance-before.txt
relay "$A" "$API_KEY" retry-a
relay "$B" "$API_KEY" retry-b
sqlcounts > retry-after.txt
balances > retry-balance-after.txt
curl -fsS -H "Authorization: Bearer $PAT" "$SITE/api/pricing" |
  jq --arg g "$SUPPLIER" --arg m "$VARIANT" '.group_model_ratio[$g][$m] // .group_ratio[$g]'
jq --arg m "$VARIANT" '.model=$m' request.json > variant.json
relay "$A" "$PRICE_KEY" variant-price variant.json
relay "$B" "$BALANCED_KEY" variant-balanced variant.json
```

在 A 控制台顺序保存渠道状态、价格和供应商资料，再修改测试密钥路由策略。每秒直连 A/B 获取状态、报价并重放请求，记录提交与首次一致时间以及实例主题修订。用两位管理员分别访问 /system-settings/billing/group-pricing，验证分组模型选择仅含启用渠道，先保存不同字段，再抢写同一字段；普通账号打开应到 /403。

**通过** 渠道、价格、资料和密钥策略按 README 时间预算在 B 可见。不同字段同时保留，同字段有冲突提示。普通重试里成功上游、倍率、来源和扣款一致，同价和降价无额外预扣，涨价只有既有补扣操作，无独立余额查询。订阅不足预期 403、较贵上游无命中、初始订阅和密钥预扣退回，记录 `quota of the final delta uncovered` 是否出现。T18 报价与日志使用同一有效倍率，排序用无速度样本或同速供应商做对照。**失败留存** 上游命中、请求 ID、结算和供应商日志、SQL 差值、管理员响应和节点修订。

## SV05 订阅传播、共享余额

**前置** 预热同一个未订阅测试用户，有限额密钥和固定费用。用不同密钥并发时分别检查用户余额，使用同一密钥并发时同时检查密钥余额。TOKEN_CACHE_KEY 采用部署计算的 token:HMAC，使用去掉 sk- 的密钥与 CryptoSecret，勿输出原始密钥。

```bash
balances
sqlcounts > wallet-before.txt
relay "$A" "$API_KEY" wallet-a & a=$!
relay "$B" "$API_KEY" wallet-b & b=$!
wait "$a"; wait "$b"
sleep 10
balances
sqlcounts > wallet-after.txt
redis-cli -u "$REDIS_URL" HGET "user:$USER_ID" Quota
redis-cli -u "$REDIS_URL" HMGET "$TOKEN_CACHE_KEY" RemainQuota UsedQuota
```

在 A 控制台开通订阅后，对 A/B 按秒执行 `relay "$A" "$API_KEY" sub-a; relay "$B" "$API_KEY" sub-b`，从日志对照资金来源和时间戳。另设到期落在 TTL 窗口的订阅，重放到期前后请求。观察测试余额键的 `PTTL` 直至自然到期，提交超剩余余额请求。Redis 短时停机恢复后复验。

**通过** 钱包窗口没有新增订阅资格查询或订阅写入。两笔成功后请求数增 2，使用量增加结算总额，数据库与 Redis 余额一致，超额拒绝且余额不变。开通后 A 首笔用订阅，B 默认 60 秒内切换，到期后回钱包。**失败留存** 测试账户、SQL 差值、缓存 TTL、两节点日志、余额与来源，不保存缓存凭据。

## SV06 用户开关、WS 与报价权限

**前置** 两个不同策略的 auto 密钥、两个节点已预热，启用统计且测试窗口有样本。关闭所有候选前逐项记录原设置，结束后恢复。登录后的定价模块应要求身份。

```bash
sqlcounts > preferences-before.txt
preference false
for n in "$A" "$B"; do
  relay "$n" "$PRICE_KEY" preference-price
  relay "$n" "$BALANCED_KEY" preference-balanced
done
sqlcounts > preferences-after.txt
for credential in "$PAT" "$HIDDEN_PAT"; do
  curl -fsS -H "Authorization: Bearer $credential" "$SITE/api/pricing" -o pricing.json
  wc -c < pricing.json
  stats "$SITE" "$credential" | jq .
done
preference true
```

分别用 A/B 的 ws/wss 直连地址执行 SV02 的 websocat 命令。完成一轮后保持连接，从 A 关闭锁定供应商，再提交同模型的 response.create。重新开启后建新连接复验。浏览器在 /pricing 用 Network 过滤 supplier-stats，在卡片、表格间切换，打开一个有供应商的详情，两次间隔小于 60 秒。刷新详情检查最后一家供应商的开关状态；清空候选再执行 relay 请求。对重启后尚未刷新且最终能成功刷新的节点分别请求报价和指标。

**通过** 两节点跳过关闭分组，全部关闭时 HTTP 403 / access_denied，恢复后可选。WS 下一轮拒绝且上游无新命中。预热到选路的 SQL 由 SV03 和前后差值核实，完整转发的余额 SQL 单独计。列表零指标请求、详情一次、60 秒内重开复用。页面开关立即更新且刷新后保持，指标未刷新为 -1 并显示不可用，刷新后为非负且仅列可见、有样本供应商。保存定价响应字节数，在 500 模型、20 供应商、10% 独立倍率夹具下与基线比较约 32 KB 增量。**失败留存** 网络记录、WS 帧和上游计数、SQL 差值、快照时间与脱敏 JSON。

## SV07 快照与查询计划

**前置** 与部署同版本 PostgreSQL，真实指标密度及真实 Redis。启用统计后在 A/B 产生同模型流量。

```bash
psql "$PG_DSN" -X -v ON_ERROR_STOP=1 <<'SQL'
EXPLAIN (ANALYZE, BUFFERS)
SELECT * FROM perf_metrics
WHERE bucket_ts >= extract(epoch FROM date_trunc('hour',now()) - interval '1 hour')::bigint
  AND bucket_ts <= extract(epoch FROM now())::bigint;
SQL
redis-cli -u "$REDIS_URL" --scan --pattern 'perf:*' | wc -l
redis-cli -u "$REDIS_URL" INFO commandstats
stats "$A" "$PAT"; stats "$B" "$PAT"
dc stop redis
sleep 55
stats "$A" "$PAT"; stats "$B" "$PAT"
dc start redis
dc logs --since 3m gateway-a gateway-b | rg 'failed to refresh supplier statistics'
```

再复验独立 PostgreSQL 数据源中断（SV11），恢复后重取快照。**通过** 记录行数、扫描和缓冲信息，合并刷新在 20 秒内完成，两个节点同批样本成功刷新后可见。确实发生刷新错误时保留旧值、年龄增长，恢复后下一次成功刷新回落。**失败留存** 计划、Redis 命令计数与扫描键数、两节点快照、刷新错误。

## SV08 吞吐与日志批量

**前置** 在负载机生成专用钱包压测文件，另准备 5% 订阅与其余钱包流量的 targets。先确认隔离环境的限流配额覆盖目标速率，独立保留限流开启的验证窗口。长连接容量用代表性的 SSE/WS 客户端另行施加，逐级增加至 60000 连接。先跑单节点及同配置基线，测单机参考值后再三节点。验收前约定 SLA，未设 SLA 时保存分位数并仅以达到目标速率、无容量性丢包和无持续积压作为容量通过判据。

```bash
printf 'POST %s/v1/chat/completions\nAuthorization: Bearer %s\nContent-Type: application/json\n@%s/request.json\n' "$SITE" "$API_KEY" "$PWD" > wallet.targets
logcounts() {
  psql "$LOG_PG_DSN" -X -Atc "SELECT sum(calls),sum(rows) FROM pg_stat_statements WHERE query ILIKE 'INSERT INTO %logs%'"
}
sqlcounts > peak-before.txt; logcounts
redis-cli -u "$REDIS_URL" INFO commandstats > redis-before.txt
vegeta attack -rate=3000/s -duration=10m -targets=wallet.targets -max-workers=60000 -connections=60000 |
  tee wallet.bin | vegeta report
sqlcounts > peak-after.txt; logcounts
redis-cli -u "$REDIS_URL" INFO commandstats > redis-after.txt
vegeta attack -rate=3000/s -duration=60s -targets="$MIXED_TARGETS" | tee mixed.bin | vegeta report
curl -fsS -b "$ROOT_COOKIE" -H "New-Api-User: $ROOT_ID" "$SITE/api/performance/stats"
for n in gateway-a gateway-b gateway-c; do dc exec "$n" find /data/logs -name '*.jsonl' -print; done
psql "$PG_DSN" -X -c "SELECT pid,wait_event,state,left(query,120) FROM pg_stat_activity WHERE datname=current_database() AND wait_event IS NOT NULL;"
```

在稳态 60 秒采集 SQL，负载持续运行时执行 `sqlcounts > steady-before.txt; sleep 60; sqlcounts > steady-after.txt`。比较每条模板的 calls/60、余额事务、热点行锁、DB 池等待、冷鉴权与单节点回源。另将上游改为持续约 20 秒的 SSE 夹具，用以下命令核对约 60000 在途。独立用 SV02 的 WS 客户端验证连接存续及断开，在阶梯负载下监控代理 FD。并行运行一次 relay，从响应头读取 X-Oneapi-Request-Id，然后轮询日志可见性。

```bash
jq '.stream=true' request.json > stream.json
sed 's@/request.json$@/stream.json@' wallet.targets > stream.targets
vegeta attack -rate=3000/s -duration=60s -timeout=40s -targets=stream.targets \
  -max-workers=75000 -connections=75000 | tee stream.bin | vegeta report
psql "$LOG_PG_DSN" -X -v rid="$REQUEST_ID" <<'SQL'
SELECT 1 FROM logs WHERE request_id = :'rid';
SQL
```

**通过** 10 分钟约 180 万个成功样本时约 180 万消费日志。满批约 12 INSERT/s，默认定时估算约 16/s 作为参考，分节点、低批填充和错误日志单独解释。普通钱包每个余额表约 3000 UPDATE/s，订阅占 5% 时约 150 个订阅预扣事务/s。日志最终可见、正常窗口积压无持续增长，达到目标 RPS 和连接并记录吞吐、错误率、延迟与实际规格。**失败留存** *.bin、客户端/代理 FD、SQL 差值、Redis 命令、系统资源、队列与日志可见时间。

## SV09 独立日志库、回放与 ClickHouse

**前置** 分别以独立 PostgreSQL 及 ClickHouse 日志库启动隔离环境，ClickHouse 命令只在后者执行，数据库主库正常，日志容器名由 LOG_DB_CONTAINER 指定。在专用测试用户产生可准确计数的日志，预先从暂存卷复制一个尚待重放的完整批文件至安全路径。

```bash
docker stop "$LOG_DB_CONTAINER"
relay "$SITE" "$API_KEY" log-outage
dc exec gateway-a find /data/logs -name 'relay-*.jsonl' -print
docker start "$LOG_DB_CONTAINER"
clickhouse-client --query 'SHOW CREATE TABLE logs'
clickhouse-client --query 'SYSTEM FLUSH LOGS'
clickhouse-client --query "SELECT query,written_rows FROM system.query_log WHERE type='QueryFinish' AND query ILIKE 'INSERT INTO%logs%' ORDER BY event_time DESC LIMIT 20"
clickhouse-client --query "SELECT count(),uniqExact(request_id) FROM logs WHERE username='t07-bench' AND type=2"
```

通过 A 直连触发落盘或检查三个节点。以 A 的默认目录为例，`BATCH_NAME` 为已保存文件原名，`BATCH_COPY` 为完整副本的本地路径。第一次回放成功且在 ClickHouse 去重窗口内时，执行以下命令后重新计数。

```bash
dc cp "$BATCH_COPY" gateway-a:/data/logs/relay-spool/.replay-check.tmp
dc exec gateway-a mv /data/logs/relay-spool/.replay-check.tmp "/data/logs/relay-spool/$BATCH_NAME"
```

单独停止 Redis 复验日志写入，并用 SV03 的坏行测试核对健康文件继续回放。**通过** 日志库单独故障时请求仍可转发，恢复后健康暂存件清空且消费日志齐全，ClickHouse 多行批写，窗口内回放次数不改变总行数。**失败留存** 文件名和校验和、队列指标、表设置、written_rows、网关重试日志。

## SV10 网关节点故障

**前置** SV08 已稳定运行且三节点有 N−1 容量。选择正在转发请求的 A，保持流和 WebSocket 打开。模拟突发失效用停止容器，另测正常摘除再停止。

```bash
dc stop gateway-a
dc ps
relay "$SITE" "$API_KEY" without-a
dc start gateway-a
curl -fsS -b "$ROOT_COOKIE" -H "New-Api-User: $ROOT_ID" "$SITE/api/system-info/instances" | jq .
```

**通过** 后续新请求走 B/C，代理在短暂故障发现期后稳定。旧连接在客户端重连后恢复，不透明重放已发出的付费请求。复跑 SV08 检查 N−1 容量。A 恢复后仍只有一个主节点，查看暂存队列和任务补跑。**失败留存** Nginx upstream 日志、容器时间线、客户端重连与请求 ID、节点角色与任务记录。

## SV11 Redis、PostgreSQL 停机和数据库变慢

**前置** A/B 预热。为冷账户、热钱包旁路、必须预扣、订阅不足、倍率重试、WS 再提交分别准备夹具。以下每轮应独立执行并确认恢复后再继续，异常退出也应恢复服务。

```bash
( trap 'dc start redis' EXIT
  dc stop redis
  relay "$A" "$API_KEY" redis-down
  relay "$B" "$BALANCED_KEY" redis-down-b
)
( trap 'dc start postgres' EXIT
  dc stop postgres
  relay "$A" "$API_KEY" pg-down
  relay "$B" "$BALANCED_KEY" pg-down-b
)
( trap 'dc unpause postgres' EXIT
  dc pause postgres
  relay "$A" "$API_KEY" pg-stalled
)
```

另外将两节点的 PostgreSQL URL 分别经独立 Toxiproxy 转发，在仅影响 A 的 `t16-pg-a` 上做真实网络延迟，而非完全停顿。

```bash
( trap 'toxiproxy-cli toxic remove -n pg-delay t16-pg-a' EXIT
  toxiproxy-cli toxic add -n pg-delay -t latency -a latency=2000 t16-pg-a
  relay "$A" "$API_KEY" pg-slow-a
  relay "$B" "$API_KEY" pg-slow-b
)
balances
sqlcounts
dc logs --since 10m gateway-a gateway-b
```

对每个夹具、两个节点和已建立的 WS 重放 SV04–SV06 对应请求。**通过** Redis 故障时已热身份和选路快照仍可用，回源有上限，预热订阅不增加订阅 SQL。数据库停机/变慢时明确记录转发能否继续、冷查和同步写的失败或延迟、代理超时和恢复积压。现有基线允许旁路成功但余额写回失败，强制预扣无法确认时应拒绝且不命中后续供应商。恢复后核对退款、统计、日志和实扣。只有完整付费链持续成功且扣费一致时才算满足单依赖故障持续转发目标。**失败留存** 各阶段 HTTP 与上游命中、SQL 和池/锁等待、熔断与恢复时间、账务差额及 44/16(b) 复现证据。

## SV12 Redis 慢、熔断、分区、认证与容量

**前置** 两节点 Redis 连接各经 Toxiproxy，代理名 t15-node-a 和 t15-node-b。两节点预热同账户，余额恰好够一笔并需要预扣。分别以钱包余额和密钥余额为瓶颈执行。

```bash
( trap 'toxiproxy-cli toxic remove -n redis-delay t15-node-a' EXIT
  toxiproxy-cli toxic add -n redis-delay -t latency -a latency=2000 t15-node-a
  relay "$A" "$API_KEY" slow-a & a=$!
  relay "$B" "$API_KEY" slow-b & b=$!
  wait "$a"; wait "$b"
)
redis-cli -u "$REDIS_URL" GET quota:balance:epoch
balances
psql "$LOG_PG_DSN" -X -c "SELECT count(*),sum(quota) FROM logs WHERE user_id=$USER_ID AND token_id=$TOKEN_ID AND type=2;"
```

使用 `toxiproxy-cli toggle t15-node-a` 单节点阻断并重放，再次 toggle 恢复。重置余额夹具并对 A/B 同时注入同一 2 秒延迟，随后移除两个 toxic，重放预扣及 SV05 的余额对照。切断 Redis 后在另一健康路径撤销已热密钥，逐秒请求并记录自身到期和最长 60 秒窗口；按 SV08 记录不同密钥的冷回源与单热点钱包的事务和行锁。

**通过** 两并发请求只有一笔成功，恢复后再次提交余额不足；数据库、Redis 与消费日志一致。按健康、慢、熔断、恢复四阶段看单操作 20 ms、采用预算上下文的请求 Redis 合计 40 ms，熔断快速失败，探针成功后纪元推进。全链延迟需扣除数据库和上游耗时分析。已撤销身份最多 60 秒被拒绝，密钥自身到期更早时及时拒绝。**失败留存** 两节点分阶段 status/latency、Toxiproxy 状态、epoch 及余额、鉴权回源率、行锁和统计。

## SV13 T19 合入后故障回归

**前置** 当前未收到 T19 实现报告。此项据 T19 任务书预置，在 T19 合入后按其实际测试名称及写回队列指标补齐。使用两节点、真实 Redis、隔离 PostgreSQL、独立暂存卷。

```bash
go test -race -count=1 ./model
go test -count=1 -v ./e2e/hotpath
```

复跑 SV11 高余额旁路故障，在数据库恢复前验证跨节点余额键过期无法载入未扣旧余额。对暂存回放分别执行优雅停机、重启和重复回放。**通过** 200 个成功转发的同步写失败增量恢复后全部入账且只入账一次，订阅近 MaxInt64 的补扣饱和且不清零，正常态 SQL 例外表不变。**失败留存** 扩展 T14 回归的输出、暂存校验和、缓存/数据库状态、饱和告警。T15b 合入后另将其新增参数和专项测试补入 SV12。
