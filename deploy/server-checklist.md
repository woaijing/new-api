# 服务器验证清单

在经授权的隔离预发布环境执行。确认代理及依赖仅供此轮验证，记录提交、镜像摘要、节点角色、磁盘类型和依赖版本。保存脱敏的 SQL、请求 ID、HTTP 状态、日志、时间戳和容器事件。命令从发布检出根目录的 Bash 会话执行。

## 单机执行说明

4 vCPU、7.7 GiB 的机器可以做功能、账务一致性、配置传播、重放、限流和故障隔离。SV08 的 3,000 请求/秒、约 60,000 个在途连接，以及 SV10 的 N−1 容量和 SV12 的锁竞争上限，在负载机与服务共用主机时只记录指示性数字。先用小并发确认信号，再逐级增加，对照客户端 CPU、网关 CPU、容器限流、内存、打开文件和 DB 连接池。记录实际达到的速率与并发。若要确认容量目标，在独立负载机上复跑。

在 Ubuntu 按架构从 [oha Releases](https://github.com/hatoo/oha/releases) 安装 Linux 预编译二进制到 PATH，记录 `oha --version`。以下以 `taskset -c 3` 将负载生成限制在一个核，适用于 CPU 编号 0–3。需要更严格隔离时，可把网关容器放在 CPU 0–2，或用 Docker `--cpus=1` 限制负载容器，再记录实际约束。没有额外负载机时，负载进程和网关仍会争用内存与磁盘。

## 启动测试上游与准备夹具

先按 [部署说明](README.md) 填好 `deploy/.env`。在专用空业务库中运行以下命令。设置 `ROOT_PASSWORD` 和 `TEST_PASSWORD` 后再执行，已初始化的库额外设置实际 `ROOT_NAME`。仅在确认隔离实例的支付条款后设 `CONFIRM_TEST_PAYMENT_TERMS=yes`。既有实例若开启了登录密码加密、验证码或强制额外验证，请使用专用空实例运行种子脚本。产物含密钥，应置于权限 0700 的目录中。

```bash
umask 077
set -o pipefail
dc() { docker compose --env-file deploy/.env -f deploy/compose.yml -f deploy/testkit/compose.testkit.yml "$@"; }
dc config --quiet
dc up -d --build --wait
A=http://127.0.0.1:13001
B=http://127.0.0.1:13002
C=http://127.0.0.1:13003
SITE=http://127.0.0.1:8080
WS_BASE=ws://127.0.0.1:8080
MOCK=http://127.0.0.1:19000
curl -fsS --retry 5 --retry-connrefused "$MOCK/healthz"
mkdir -p .server-check
cd .server-check
SEED_ENV="$PWD/t23.env"
GATEWAY="$A" MOCK_BASE=http://mock:9000 SEED_ENV="$SEED_ENV" \
  CONFIRM_TEST_PAYMENT_TERMS=yes ROOT_PASSWORD="$ROOT_PASSWORD" TEST_PASSWORD="$TEST_PASSWORD" \
  bash ../deploy/testkit/seed.sh
source "$SEED_ENV"
cd ..
```

脚本重复执行会复用同名夹具和密钥，补足钱包并恢复种子配置中的选项和渠道配置。保留 `t23.env`，PAT 明文只在创建时返回。脚本写入的 `*_ACCESS` 是短期控制台 JWT，`*_COOKIE` 是刷新 Cookie 文件。在各段开始前如已过期，重新登录并更新对应 JWT；可从隔离浏览器会话获取，或在终端运行下方 `dashboard_login`。故障试验期间保留现有余额，避免重跑种子时补足额度。

定义 `PG_DSN`、`LOG_PG_DSN`、`REDIS_URL` 为服务器可访问的隔离依赖地址。同库时两个 PostgreSQL URL 相同。回归测试另用空库 `TEST_POSTGRES_DSN`、`TEST_PERF_POSTGRES_DSN`（URL 形式，不设 search_path），`TEST_HOTPATH_REDIS_ADDR` 指向可清理的专用 Redis。业务验证库启用 `shared_preload_libraries=pg_stat_statements` 后启动 PostgreSQL，执行 `psql "$PG_DSN" -c 'CREATE EXTENSION IF NOT EXISTS pg_stat_statements'`。收集累计差值，保留历史统计。从主机使用 `psql`、`redis-cli`、`websocat`，或配置等效的容器客户端。Docker Compose 默认未发布数据库与 Redis 端口。

```bash
jq -nc --arg model "$MODEL" '{model:$model,messages:[{role:"user",content:"ping"}]}' > request.json
dashboard_login() {
  jq -nc --arg u "$1" --arg p "$2" '{username:$u,password:$p}' |
    curl -fsS -X POST -c "$3" -H 'Content-Type: application/json' --data-binary @- "$A/api/user/login" |
    jq -er '.data.access_token'
}
root_api() {
  curl -fsS -H "Authorization: Bearer $ROOT_ACCESS" -H "New-Api-User: $ROOT_ID" "$@"
}
mock_set() { curl -fsS -X PUT --json "$2" "$MOCK/_admin/s/$1"; }
mock_stats() { curl -fsS "$MOCK/_admin/s/$1/stats"; }
mock_reset() { curl -fsS -X DELETE "$MOCK/_admin/s/$1/stats"; }
# 模型端点按身份计数。PUT 替换行为，DELETE 只清计数。
# status_count 为 0 时返回成功。stall_after 从 1 开始，每次等待客户端取消。
# 示例 mock_set "$PRIMARY_MOCK" '{"status":429,"status_count":1}'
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
   SELECT id,remain_quota,used_quota FROM tokens WHERE id=${1:-$TOKEN_ID};
   SELECT id,used_quota FROM channels WHERE id IN ($CHANNEL_ID,$BACKUP_CHANNEL_ID,$THIRD_CHANNEL_ID);"
}
preference() {
  jq -nc --arg model "$MODEL" --arg group "${2:-$GROUP}" --argjson enabled "$1" '{model:$model,group:$group,enabled:$enabled}' |
    curl -fsS -H "Authorization: Bearer $USER_ACCESS" -H "New-Api-User: $USER_ID" -X PUT -H 'Content-Type: application/json' --data-binary @- "$A/api/user/supplier-preference" |
    jq -e '.success'
}
stats() {
  curl -fsS -G -H "Authorization: Bearer $2" --data-urlencode "model=${3:-$MODEL}" "$1/api/pricing/supplier-stats"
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

**前置** 三节点正常启动，根管理员会话有效，假上游为默认行为。

```bash
dc ps
dc exec nginx nginx -t
root_api "$SITE/api/system-info/instances" | jq .
for n in gateway-a gateway-b gateway-c; do
  dc exec "$n" sh -ec 'cd /data/logs && p=$(mktemp ./link-check.XXXXXX) && trap "rm -f \"$p\" \"$p.link\"" EXIT && ln "$p" "$p.link"'
done
jq '.stream=true' request.json > stream.json
curl -fNsS "$SITE/v1/chat/completions" -H "Authorization: Bearer $API_KEY" -H 'Content-Type: application/json' --data-binary @stream.json
websocat -H="Authorization: Bearer $API_KEY" "$WS_BASE/v1/responses"
# 在交互会话输入由以下命令生成的 JSON（在另一终端执行）
# jq -nc --arg m "$MODEL" '{type:"response.create",model:$m,input:"ping"}'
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

**前置** A/B 直连预热，使用 AUTO_KEY 固定供应商顺序。默认 RetryTimes 为 1，首选组可有两次尝试。为同价、降价、涨价、订阅余额介于两价格及 T18 普通模型/变体倍率冲突准备独立夹具。用独立窗口先测无倍率再测有倍率。

```bash
mock_reset "$PRIMARY_MOCK"; mock_reset "$BACKUP_MOCK"
sqlcounts > retry-before.txt
balances "$AUTO_TOKEN_ID" > retry-balance-before.txt
mock_set "$PRIMARY_MOCK" '{"status":429,"status_count":4}'
relay "$A" "$AUTO_KEY" retry-a
relay "$B" "$AUTO_KEY" retry-b
mock_stats "$PRIMARY_MOCK"; mock_stats "$BACKUP_MOCK"
mock_set "$PRIMARY_MOCK" '{}'
sqlcounts > retry-after.txt
balances "$AUTO_TOKEN_ID" > retry-balance-after.txt
curl -fsS -H "Authorization: Bearer $PAT" "$SITE/api/pricing" |
  jq --arg g "$SUPPLIER" --arg m "$VARIANT" '.group_model_ratio[$g][$m] // .group_ratio[$g]'
jq --arg m "$VARIANT" '.model=$m' request.json > variant.json
relay "$A" "$PRICE_KEY" variant-price variant.json
relay "$B" "$BALANCED_KEY" variant-balanced variant.json
```

在 A 控制台顺序保存渠道状态、价格和供应商资料，再修改测试密钥路由策略。每秒直连 A/B 获取状态、报价并重放请求，记录提交与首次一致时间以及实例主题修订。用两位管理员分别访问 /system-settings/billing/group-pricing，验证分组模型选择仅含启用渠道，先保存不同字段，再抢写同一字段；普通账号打开应到 /403。

在分组价格页面分别把 `BACKUP_GROUP` 对 `MODEL` 的单独倍率设为 1、0.5、2。每轮单独将首选设为两次 429，使用 `AUTO_KEY` 发一笔，核对钱包、密钥和备选上游。验证订阅不足时，将钱包账号绑定到一份 1,500 额度的测试计划，设为只用订阅，重跑倍率为 2 的用例。首选需要 1,000，备选需要 2,000。在记录退款后撤销该临时订阅、恢复偏好和倍率。核对变体时还要查普通模型，并保存 `VARIANT` 在两种策略下的消费日志。

**通过** 渠道、价格、资料和密钥策略按 README 时间预算在 B 可见。不同字段同时保留，同字段有冲突提示。普通重试里成功上游、倍率、来源和扣款一致，同价和降价无额外预扣，涨价只有既有补扣操作，无独立余额查询。订阅不足预期 403、较贵上游无命中、初始订阅和密钥预扣退回，记录 `quota of the final delta uncovered` 是否出现。T18 报价与日志使用同一有效倍率，排序用无速度样本或同速供应商做对照。**失败留存** 上游命中、请求 ID、结算和供应商日志、SQL 差值、管理员响应和节点修订。

## SV05 订阅传播、共享余额

**前置** 预热同一个未订阅测试用户，有限额密钥和固定费用。用不同密钥并发时分别检查用户余额，使用同一密钥并发时同时检查密钥余额。配置 `CRYPTO_SECRET` 为部署使用的实际值。先关闭 shell 命令追踪。

```bash
balances
TOKEN_CACHE_KEY=token:$(printf '%s' "${API_KEY#sk-}" | openssl dgst -sha256 -hmac "$CRYPTO_SECRET" -r | awk '{print $1}')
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

使用种子账号 `SUB_USER` 和 `SUB_KEY` 先确认订阅消耗。为验证跨节点切换，另在 A 用种子 `PLAN_ID` 给 `USER_ID` 开通订阅后，对 A/B 按秒执行 `relay "$A" "$API_KEY" sub-a; relay "$B" "$API_KEY" sub-b`，从日志对照资金来源和时间戳。本轮完成后撤销给钱包账号临时绑定的订阅。另设到期落在 TTL 窗口的订阅，重放到期前后请求。观察测试余额键的 `PTTL` 直至自然到期，提交超剩余余额请求。Redis 短时停机恢复后复验。

**通过** 钱包窗口没有新增订阅资格查询或订阅写入。两笔成功后请求数增 2，使用量增加结算总额，数据库与 Redis 余额一致，超额拒绝且余额不变。开通后 A 首笔用订阅，B 默认 60 秒内切换，到期后回钱包。**失败留存** 测试账户、SQL 差值、缓存 TTL、两节点日志、余额与来源，不保存缓存凭据。

## SV06 用户开关、WS 与报价权限

**前置** 两个不同策略的 auto 密钥、两个节点已预热，启用统计且测试窗口有样本。关闭所有候选前逐项记录原设置，结束后恢复。登录后的定价模块应要求身份。在站长设置中把模型广场切换为要求登录，复验完恢复。

```bash
sqlcounts > preferences-before.txt
preference false
for n in "$A" "$B"; do
  relay "$n" "$PRICE_KEY" "preference-price-${n##*:}"
  relay "$n" "$BALANCED_KEY" "preference-balanced-${n##*:}"
done
sqlcounts > preferences-after.txt
for credential in "$PAT" "$HIDDEN_PAT"; do
  curl -fsS -H "Authorization: Bearer $credential" "$SITE/api/pricing" -o pricing.json
  wc -c < pricing.json
  stats "$SITE" "$credential" | jq .
done
preference false "$BACKUP_GROUP"
relay "$A" "$PRICE_KEY" preference-all
jq -e '.error.code == "access_denied"' preference-all.json
preference true
preference true "$BACKUP_GROUP"
```

分别用 A/B 的 ws/wss 直连地址执行 SV02 的 websocat 命令。完成一轮后保持连接，从 A 关闭锁定供应商，再提交同模型的 response.create。重新开启后建新连接复验。浏览器在 /pricing 用 Network 过滤 supplier-stats，在卡片、表格间切换，打开一个有供应商的详情，两次间隔小于 60 秒。刷新详情检查最后一家供应商的开关状态；清空候选再执行 relay 请求。对重启后尚未刷新且最终能成功刷新的节点分别请求报价和指标。

在种子用户的密钥表单中打开 auto 分组，依次保存并重开手动顺序、价格优先、速度优先、均衡四种策略。用临时密钥保留种子密钥原值。把主备速度拉开时可设 `mock_set "$BACKUP_MOCK" '{"header_delay_ms":300}'` 并用直连主备密钥各发一笔积累样本。快照刷新后确认速度策略按样本生效，恢复假上游默认配置。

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

**前置** 独立设置负载窗口，确认额度与限流配置足够，并保留验证限流开启的窗口。先单节点测基线，再测三节点。记录 SLA 和测试机资源。下列 `RATE` 从 100 起逐级提高，目标 3,000。超过单机资源预算时记录上限，再停止升级。

```bash
RATE=${RATE:-100}
CONCURRENCY=${CONCURRENCY:-64}
logcounts() {
  psql "$LOG_PG_DSN" -X -Atc "SELECT sum(calls),sum(rows) FROM pg_stat_statements WHERE query ILIKE 'INSERT INTO %logs%'"
}
run_load() {
  taskset -c 3 oha --no-tui -m POST -D "$3" -H "Authorization: Bearer $2" \
    -H 'Content-Type: application/json' -z "$4" -q "$5" -c "$6" --latency-correction "$1/v1/chat/completions"
}
sqlcounts > peak-before.txt; logcounts
redis-cli -u "$REDIS_URL" INFO commandstats > redis-before.txt
mock_set "$PRIMARY_MOCK" '{}'
mock_reset "$PRIMARY_MOCK"
run_load "$SITE" "$API_KEY" request.json 10m "$RATE" "$CONCURRENCY" | tee wallet.txt
mock_stats "$PRIMARY_MOCK" > wallet-mock.json
sqlcounts > peak-after.txt; logcounts
redis-cli -u "$REDIS_URL" INFO commandstats > redis-after.txt
# 两个负载进程共用同一个 CPU 核；对照实际完成的 95% / 5% 比例。
run_load "$SITE" "$API_KEY" request.json 60s "$((RATE-RATE/20))" "$CONCURRENCY" > mixed-wallet.txt & a=$!
run_load "$SITE" "$SUB_KEY" request.json 60s "$((RATE/20))" "$((CONCURRENCY/10+1))" > mixed-sub.txt & b=$!
wait "$a"; wait "$b"
root_api "$SITE/api/performance/stats"
for n in gateway-a gateway-b gateway-c; do dc exec "$n" find /data/logs -name '*.jsonl' -print; done
psql "$PG_DSN" -X -c "SELECT pid,wait_event,state,left(query,120) FROM pg_stat_activity WHERE datname=current_database() AND wait_event IS NOT NULL;"
```

稳态期间另开终端执行 `sqlcounts > steady-before.txt; sleep 60; sqlcounts > steady-after.txt`。比较模板 calls/60、余额事务、热点行锁、DB 池等待、冷鉴权与回源。SSE 使用没有 2 秒尝试上限的备选渠道，两个 10 秒块间隔产生约 20 秒连接。典型目标为 3,000/秒 × 20 秒。两端逐级提高 FD 上限，观察实际在途连接数并记录负载机争用。

在相同限速下检查网关常规访问日志输出，采集 CPU 和阻塞栈（测试实例的私网诊断端口），确认同步访问日志是否成为全局串行点，单独记录该项。

```bash
jq '.stream=true' request.json > stream.json
( trap 'mock_set "$BACKUP_MOCK" "{}"' EXIT
  mock_set "$BACKUP_MOCK" '{"chunk_delay_ms":10000}'
  run_load "$SITE" "$SUB_KEY" stream.json 60s "${STREAM_RATE:-10}" "${STREAM_CONCURRENCY:-250}" | tee stream.txt
)
relay "$SITE" "$API_KEY" log-visibility
REQUEST_ID=$(awk 'tolower($1)=="x-oneapi-request-id:" {gsub(/\r/,"",$2); print $2}' log-visibility.headers)
psql "$LOG_PG_DSN" -X -v rid="$REQUEST_ID" <<'SQL'
SELECT 1 FROM logs WHERE request_id = :'rid';
SQL
```

**通过** 记录吞吐、延迟分位数、错误率、客户端与代理 FD、实际占用和日志可见时间。以实际成功样本数核对消费日志数量。若 10 分钟达到 180 万成功样本，满批约 12 INSERT/s，默认定时估算约 16/s，各节点低批填充和错误日志单列。普通钱包每个余额表在 3,000 RPS 时约 3,000 UPDATE/s，订阅占 5% 时约 150 个订阅预扣事务/s。正常窗口积压不持续增长。保留 SQL 差值、Redis 命令与队列记录。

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
clickhouse-client --query "SELECT count(),uniqExact(request_id) FROM logs WHERE user_id=$USER_ID AND type=2"
```

通过 A 直连触发落盘或检查三个节点。以 A 的默认目录为例，`BATCH_NAME` 为已保存文件原名，`BATCH_COPY` 为完整副本的本地路径。第一次回放成功且在 ClickHouse 去重窗口内时，执行以下命令后重新计数。

```bash
dc cp "$BATCH_COPY" gateway-a:/data/logs/relay-spool/.replay-check.tmp
dc exec gateway-a mv /data/logs/relay-spool/.replay-check.tmp "/data/logs/relay-spool/$BATCH_NAME"
```

单独停止 Redis 复验日志写入，并用 SV03 的坏行测试核对健康文件继续回放。**通过** 日志库单独故障时请求仍可转发，恢复后健康暂存件清空且消费日志齐全，ClickHouse 多行批写，窗口内回放次数不改变总行数。**失败留存** 文件名和校验和、队列指标、表设置、written_rows、网关重试日志。

## SV10 网关节点故障

**前置** 先在低负载下验证行为，容量复验用 SV08。用 SV02 的命令通过 A 保持 WebSocket 打开，并用 SV08 的备选渠道夹具保持一条 SSE。模拟突发失效用停止容器，另测正常摘除再停止。

```bash
dc stop gateway-a
dc ps
relay "$SITE" "$API_KEY" without-a
dc start gateway-a
root_api "$SITE/api/system-info/instances" | jq .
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

用管理后台把测试钱包或有限额密钥设为恰好 1,000 额度，另一侧保留足额。用种子的固定价 MODEL 和 API_KEY。另在足额余额下复验 T15b，每个阶段单独记录已热请求。默认降级写入准入上限为每节点 100 次/秒，突发 16、在途 16。降低隔离节点的准入配置后，核对耗尽时返回 503、`Retry-After: 1` 且假上游计数不增加。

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

另用临时密钥或临时测试账号复验撤销和停用，记录 A/B 首次拒绝的时刻。复验单侧分区下钱包和密钥各自超额放行次数以及退款差额。

**通过** 两并发请求只有一笔成功，恢复后再次提交余额不足；数据库、Redis 与消费日志一致。按健康、慢、熔断、恢复四阶段看单操作 20 ms、采用预算上下文的请求 Redis 合计 40 ms，熔断快速失败，探针成功后纪元推进。全链延迟需扣除数据库和上游耗时分析。已撤销身份最多 60 秒被拒绝，密钥自身到期更早时及时拒绝。**失败留存** 两节点分阶段 status/latency、Toxiproxy 状态、epoch 及余额、鉴权回源率、行锁和统计。

## SV13 T19 合入后故障回归

**前置** 使用两节点、真实 Redis、隔离 PostgreSQL、独立暂存卷。

```bash
go test -race -p 1 -count=1 ./model -run '^TestQuotaBatchPostgres$'
go test -count=1 -v ./e2e/hotpath -run '^TestRelayHotPath$/^database-outage$'
```

复跑 SV11 高余额旁路故障，在数据库恢复前验证跨节点余额键过期无法载入未扣旧余额。对暂存回放分别执行优雅停机、重启和重复回放。**通过** 200 个成功转发的同步写失败增量恢复后全部入账且只入账一次，订阅近 MaxInt64 的补扣饱和且不清零，正常态 SQL 例外表不变。**失败留存** 扩展 T14 回归的输出、暂存校验和、缓存/数据库状态、饱和告警。

记录数据库恢复至暂存清空的时间。另用 SV04 的重试夹具在补扣待重放、上游仍失败时追踪退款，用同一请求 ID 对照落盘、消费日志、钱包和密钥。提交状态不明确的记录留给人工对账。复验待写标记过期早于重放完成的窗口时，单独记录迟到回填是否读取旧余额。

## SV14 渠道响应头与尝试超时

**前置** 主渠 `CHANNEL_ID` 的响应头和尝试上限分别为 1 秒和 2 秒，备选渠道为默认行为。使用 `AUTO_KEY` 保证首选顺序，备选跨组重试。以下每条请求隔离运行。捕获请求 ID、HTTP 头、SSE、两组调用及日志各一份。

```bash
jq '.stream=true' request.json > sv14-chat.json
jq -nc --arg m "$MODEL" '{model:$m,input:"ping",stream:true}' > sv14-responses.json
jq -nc --arg m "$MODEL" '{model:$m,prompt:"pixel",n:1,stream:true}' > sv14-images.json
jq -nc --arg m "$MODEL" '{model:$m,input:"ping",voice:"alloy",response_format:"pcm",stream_format:"sse"}' > sv14-audio.json

timeout_case() {
  local path=$1 file=$2 name=$3 behavior=$4
  mock_reset "$PRIMARY_MOCK"; mock_reset "$BACKUP_MOCK"
  mock_set "$PRIMARY_MOCK" "$behavior"
  curl -sSN --max-time 10 -D "$name.headers" -o "$name.body" \
    -w 'HTTP %{http_code} first=%{time_starttransfer}s total=%{time_total}s\n' \
    -H "Authorization: Bearer $AUTO_KEY" -H 'Accept-Language: zh-CN' \
    -H 'Content-Type: application/json' --data-binary "@$file" "$A/v1/$path"
  mock_stats "$PRIMARY_MOCK"; mock_stats "$BACKUP_MOCK"
}
(
  trap 'mock_set "$PRIMARY_MOCK" "{}"' EXIT
  mock_set "$BACKUP_MOCK" '{}'
  timeout_case chat/completions request.json sv14-headers '{"header_delay_ms":1500}'
  for pair in 'chat/completions chat' 'responses responses' 'images/generations images' 'audio/speech audio'; do
    read -r path fixture <<< "$pair"
    timeout_case "$path" "sv14-$fixture.json" "sv14-before-$fixture" '{"first_chunk_delay_ms":2600}'
    chunks=1
    # Chat 会暂存首帧，第二帧抵达后客户端才收到内容。
    [[ $fixture != chat ]] || chunks=2
    timeout_case "$path" "sv14-$fixture.json" "sv14-after-$fixture" "{\"stall_after\":$chunks}"
  done
)
go test -race -count=1 -v ./e2e/hotpath -run '^TestRelayHotPath$'
```

**通过** 响应头超时每次约 1 秒。流式首条业务数据前超时每次约 2 秒，备选命中一次并完成。种子默认 RetryTimes=1，本机观察到首选组先命中两次，因此整体约 2 秒或 4 秒。首条业务数据后卡住在约 2 秒中断，备选计数为 0，出现协议错误和对应日志。没有终止用量的音频用已实际发送的 PCM 字节数核对估算。日志通过响应头里的请求 ID 查 `/api/log/?request_id=…`。互转在高级自定义渠道中配置：用 `openai_chat_completions_to_openai_responses` 将 chat 请求发到假上游 `/v1/responses`，用 `openai_responses_to_openai_chat_completions` 将 Responses 请求发到 `/v1/chat/completions`。分别复制主备渠道的超时与身份配置并重跑，同步记录实际请求路径。

热路径守护检查 `channel-timeouts` 与 `stream` 的 SQL 计数、`fixed` 与 `fixed-2000` 的批量增幅及 `database-outage`、`redis-outage` 的既有断言。复核 `relay/channel/attempt_timeout.go`、`relay/helper/stream_scanner.go` 与 `relay/channel/openai`，计时器归单次尝试，流锁归单条流。

## SV15 渠道表单

**前置** 浏览器通过 `SITE/channels` 登录种子根账号和 `ADMIN_USER`。给普通管理员授予必要的渠道读取、敏感写入、修改和操作权限后复验。该页面为人工验证。

1. 新建 OpenAI 渠道。确认默认只选 `default`，供应商字段排在服务商和名称前，`THIRD_GROUP` 显示名称和隐藏标记。填 `http://mock:9000/s/t23-ui` 和假密钥 `testkit`。
2. 先加入 `MODEL` 和 `t23-unpriced-1`，确认缺价提示只有后者。价格链接在新标签页打开。追加 `t23-unpriced-2` 至 `t23-unpriced-6`，展开后确认六项且可以保存。使用种子模型外的单独临时渠道，或在 SV14、SV16 前清理。
3. 编辑 `MULTI_CHANNEL_ID`，确认 `BACKUP_GROUP`、`THIRD_GROUP` 与指标提示均存在。直接保存重开，确认分组不变且顶部保留价格说明。清空测试模型后执行渠道测试，假上游应收到调用，渠道测试使用列表首项。执行前后运行：

```bash
mock_reset "$MULTI_MOCK"
root_api "$A/api/channel/$MULTI_CHANNEL_ID" | jq '.data | {id,group,models,test_model}'
root_api "$A/api/channel/test/$MULTI_CHANNEL_ID" | jq -e '.success'
mock_stats "$MULTI_MOCK"
```

## SV16 重试尝试指标

**前置** 选同一节点取样和触发请求，确保采样窗口不跨指标时间桶过期边界。停用其他对 `MODEL` 的流量。保留首选与备选的成功基线，等快照同时出现两组再记录。

```bash
(
  set -e
  primary_status() {
    root_api -X POST --json "{\"status\":$1}" "$A/api/channel/$CHANNEL_ID/status" | jq -e '.success'
  }
  trap 'primary_status 1; mock_set "$PRIMARY_MOCK" "{}"' EXIT
  mock_set "$PRIMARY_MOCK" '{}'
  mock_set "$BACKUP_MOCK" '{}'
  relay "$A" "$API_KEY" sv16-prime-primary
  relay "$A" "$SUB_KEY" sv16-prime-backup
  sleep "${SUPPLIER_STATS_REFRESH_SECONDS:-30}"
  stats "$A" "$PAT" > sv16-before.json
  jq -e --arg p "$GROUP" --arg b "$BACKUP_GROUP" '.data[$p].request_count > 0 and .data[$b].request_count > 0' sv16-before.json
  mock_reset "$PRIMARY_MOCK"; mock_reset "$BACKUP_MOCK"
  mock_set "$PRIMARY_MOCK" '{"header_delay_ms":1500}'
  # 保持第一次尝试挂起，在它超时前摘掉首选渠，精确得到每组一次。
  relay "$A" "$AUTO_KEY" sv16-retry > sv16-retry.timings & pending=$!
  ready=false
  for i in {1..30}; do
    if mock_stats "$PRIMARY_MOCK" | jq -e '.total == 1' >/dev/null; then
      ready=true
      break
    fi
    sleep 0.02
  done
  [[ $ready == true ]]
  primary_status 2
  wait "$pending"
  cat sv16-retry.timings
  mock_stats "$PRIMARY_MOCK" | jq -e '.total == 1'
  mock_stats "$BACKUP_MOCK" | jq -e '.total == 1'
  primary_status 1
  sleep "${SUPPLIER_STATS_REFRESH_SECONDS:-30}"
  stats "$A" "$PAT" > sv16-after.json
  jq -e --slurpfile old sv16-before.json --arg p "$GROUP" --arg b "$BACKUP_GROUP" '
    .data[$p].request_count == $old[0].data[$p].request_count + 1 and
    .data[$b].request_count == $old[0].data[$b].request_count + 1 and
    .data[$p].success_rate < $old[0].data[$p].success_rate
  ' sv16-after.json
)
```

**通过** 客户端 HTTP 200，两组假上游各命中一次，两组快照请求数各加 1，首选成功率下降。对照 `avg_latency_ms` 与直接命中备选的基线，备选样本不含首选的约 1 秒等待。另保持首选渠启用、不摘除地重放，按本轮假上游实际尝试数核对指标增量。如果快照尚未更新，完成下一次刷新后再比对。热路径完整回归沿用 SV14 的真实 Redis 和专用空 PostgreSQL 命令。
