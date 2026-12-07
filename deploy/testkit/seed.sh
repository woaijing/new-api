#!/usr/bin/env bash
# Copyright (C) 2026 QuantumNous
# SPDX-License-Identifier: AGPL-3.0-or-later

set -euo pipefail
umask 077

: "${GATEWAY:?Set GATEWAY to the test master URL}"
: "${MOCK_BASE:?Set MOCK_BASE to the mock URL reachable from the gateway}"
: "${ROOT_PASSWORD:?Set ROOT_PASSWORD for the isolated root account}"
: "${TEST_PASSWORD:?Set TEST_PASSWORD for the test users}"
: "${CONFIRM_TEST_PAYMENT_TERMS:?Set to yes after accepting the payment terms for this test instance}"
[[ $CONFIRM_TEST_PAYMENT_TERMS == yes ]] || exit 1
GATEWAY=${GATEWAY%/}
MOCK_BASE=${MOCK_BASE%/}
ROOT_NAME=${ROOT_NAME:-t23root}
SEED_ENV=${SEED_ENV:-./t23.env}
MODEL=t23-fixed
VARIANT=t23-fixed@effort:high
RATIO_MODEL=t23-ratio
EXPR_MODEL=t23-expr
GROUP=t23-fast
SUPPLIER=$GROUP
BACKUP_GROUP=t23-backup
THIRD_GROUP=t23-hidden
TEST_USER=t23wallet
SUB_USER=t23sub
ADMIN_USER=t23admin
ROOT_COOKIE=$SEED_ENV.root.cookies
USER_COOKIE=$SEED_ENV.user.cookies
SUB_COOKIE=$SEED_ENV.sub.cookies
SUPPLIER_USER=t34supplier
SUPPLIER_COOKIE=$SEED_ENV.supplier.cookies
SUPPLIER_MOCK=t34-supplier
SUPPLIER_MOCK_KEY=t34-fixture-only
SUPPLIER_RATIO=1.25
[[ $MOCK_BASE =~ ^http://([a-zA-Z0-9.-]+)(:[0-9]+)?$ ]] || {
  printf "seed: MOCK_BASE must be an isolated HTTP mock origin\n" >&2
  exit 1
}
MOCK_HOST=${BASH_REMATCH[1]}

fail() { printf 'seed: %s\n' "$*" >&2; exit 1; }

# Cookie jars and the env file must live in a private directory. Never source
# existing file contents inside this script, even when resuming an interrupted run.
for file in "$SEED_ENV" "$ROOT_COOKIE" "$USER_COOKIE" "$SUB_COOKIE" "$SUPPLIER_COOKIE"; do
  [[ ! -L $file ]] || fail "refusing symlink $file"
  if [[ ! -e $file ]]; then
    (set -C; : > "$file")
  fi
  [[ -f $file && -O $file ]] || fail "expected a regular file owned by this user at $file"
done

request() {
  local method=$1 path=$2 body=${3-} reply status
  shift 2
  if (($#)); then shift; fi
  local -a args=(-sS --max-time 30 --request "$method" "$GATEWAY$path" "$@")
  if [[ -n $body ]]; then
    args+=(-H 'Content-Type: application/json' --data-binary @-)
  fi
  reply=$(curl "${args[@]}" -w $'\n%{http_code}' <<< "$body") || fail "$method $path failed"
  status=${reply##*$'\n'}
  reply=${reply%$'\n'*}
  if [[ ${ALLOW_MISSING_APPLICATION:-false} == true && $method == GET &&
        $path == /api/supplier/application && $status == 404 ]] &&
      jq -e '.code == "SUPPLIER_NOT_FOUND"' <<< "$reply" >/dev/null; then
    printf 'null\n'
    return
  fi
  if [[ $status != 2* ]] || ! jq -e '.success == true' <<< "$reply" >/dev/null; then
    jq -c '{success,code,message}' <<< "$reply" >&2 || true
    fail "$method $path rejected (HTTP $status)"
  fi
  jq -c '.data' <<< "$reply"
}

root() {
  request "$1" "$2" "${3-}" -H "Authorization: Bearer $ROOT_ACCESS" -H "New-Api-User: $ROOT_ID"
}

login() {
  local user=$1 password=$2 jar=$3
  request POST /api/user/login "$(jq -nc --arg u "$user" --arg p "$password" '{username:$u,password:$p}')" -c "$jar"
}

setup_status=$(request GET /api/setup | jq -r .status)
if [[ $setup_status == false ]]; then
  request POST /api/setup "$(jq -nc --arg u "$ROOT_NAME" --arg p "$ROOT_PASSWORD" \
    '{username:$u,password:$p,confirmPassword:$p,SelfUseModeEnabled:false,DemoSiteEnabled:false}')" >/dev/null
fi
session=$(login "$ROOT_NAME" "$ROOT_PASSWORD" "$ROOT_COOKIE")
ROOT_ID=$(jq -er '.user.id' <<< "$session")
ROOT_ACCESS=$(jq -er '.access_token' <<< "$session")

# Both login responses and /api/verify operate on the dashboard access token.
# The jar stores the refresh cookie for interactive use or refresh.
options=$(root GET /api/option/)
option_value() {
  jq -r --arg key "$1" 'map(select(.key == $key))[0].value // empty' <<< "$options"
}
put_option() {
  if [[ $(option_value "$1") != "$2" ]]; then
    root PUT /api/option/ "$(jq -nc --arg key "$1" --arg value "$2" '{key:$key,value:$value}')" >/dev/null
  fi
}
merge_option() {
  local current
  current=$(option_value "$1")
  if [[ -z $current ]]; then current='{}'; fi
  local next
  next=$(jq -cS --argjson add "$2" '. * $add' <<< "$current")
  if [[ $(jq -cS . <<< "$current") != "$next" ]]; then
    put_option "$1" "$next"
  fi
}
merge_option GroupRatio '{"t23-fast":1,"t23-backup":2,"t23-hidden":3}'
merge_option UserUsableGroups '{"auto":"Automatic routing","t23-fast":"T23 Preferred","t23-backup":"T23 Backup","t23-hidden":"T23 Hidden"}'
merge_option supplier_setting.profiles '{"t23-fast":{"display_name":"T23 Preferred"},"t23-backup":{"display_name":"T23 Backup"},"t23-hidden":{"display_name":"T23 Hidden","hidden":true}}'
merge_option group_ratio_setting.group_model_ratio '{"t23-backup":{"t23-ratio":0.5},"t23-fast":{"t23-fixed@effort:high":4,"t23-fixed":1}}'
merge_option group_ratio_setting.group_special_usable_group '{"t23-subs":{"-:t23-fast":"Test group excluded from pricing"}}'
auto=$(option_value AutoGroups)
put_option AutoGroups "$(jq -c 'reduce ["t23-fast","t23-backup","t23-hidden"][] as $g (. ; if index($g) then . else .+[$g] end)' <<< "${auto:-[]}")"
put_option RetryTimes 1
put_option LogConsumeEnabled true
put_option perf_metrics_setting.enabled true

pricing=$(root GET "/api/option/model_pricing?model=$MODEL&model=$VARIANT&model=$RATIO_MODEL&model=$EXPR_MODEL")
changes=$(jq -c '
  . as $snapshot |
  {changes: ({"t23-fixed":{"ModelPrice":0.002},
              "t23-ratio":{"ModelRatio":1,"CompletionRatio":2},
              "t23-expr":{"billing_setting.billing_mode":"tiered_expr",
                          "billing_setting.billing_expr":"p * 2 + c * 4"}} |
    to_entries | map(. as $item |
      ($snapshot.entries | map(select(.model_name == $item.key)) | first) as $existing |
      select($existing.configured != $item.value) |
      {model_name:.key,expected_version:($existing.version // $snapshot.empty_version),pricing:.value}))}' <<< "$pricing")
if jq -e '.changes | length > 0' <<< "$changes" >/dev/null; then
  root PATCH /api/option/model_pricing "$changes" >/dev/null
fi

find_id() {
  jq -er --arg field "$1" --arg name "$2" '
    [.items[]? | select(.[$field] == $name) | .id] |
    if length > 1 then error("duplicate fixture: " + $name) else .[0] // 0 end'
}

ensure_channel() {
  local name=$1 group=$2 settings=$3 priority=$4 models=$5 id body existing
  existing=$(root GET "/api/channel/search?keyword=$name") || return 1
  id=$(find_id name "$name" <<< "$existing") || return 1
  body=$(jq -nc --arg name "$name" --arg group "$group" --arg base "$MOCK_BASE/s/$name" \
     --arg models "$models" --argjson priority "$priority" \
     --arg setting "$settings" '{type:1,name:$name,group:$group,base_url:$base,
       models:$models,priority:$priority,weight:1,auto_ban:0,setting:$setting}') || return 1
  if [[ $id == 0 ]]; then
    root POST /api/channel/ "$(jq -c '{mode:"single",channel:(.+{key:"testkit",status:1})}' <<< "$body")" >/dev/null || return 1
    id=$(root GET "/api/channel/search?keyword=$name" | find_id name "$name") || return 1
  elif ! jq -e --argjson id "$id" --argjson want "$body" '
    .items[] | select(.id==$id) |
    . as $current | all($want|keys[]; $current[.] == $want[.])' <<< "$existing" >/dev/null; then
    root PUT /api/channel/ "$(jq -c --argjson id "$id" '.+{id:$id}' <<< "$body")" >/dev/null || return 1
  fi
  [[ $id != 0 ]] || fail "missing channel $name after creation"
  printf '%s\n' "$id"
}

PRIMARY_MOCK=t23-primary
BACKUP_MOCK=t23-backup
THIRD_MOCK=t23-hidden
MULTI_MOCK=t23-multi
relay_models="$MODEL,$VARIANT,$RATIO_MODEL,$EXPR_MODEL"
CHANNEL_ID=$(ensure_channel "$PRIMARY_MOCK" "$GROUP" '{"response_header_timeout":1,"attempt_timeout":2,"responses_websocket_enabled":true}' 100 "$relay_models")
BACKUP_CHANNEL_ID=$(ensure_channel "$BACKUP_MOCK" "$BACKUP_GROUP" '{"responses_websocket_enabled":true}' 100 "$relay_models")
THIRD_CHANNEL_ID=$(ensure_channel "$THIRD_MOCK" "$THIRD_GROUP" '{}' 100 "$relay_models")
# The form fixture uses two priced models at lower priority.
MULTI_CHANNEL_ID=$(ensure_channel "$MULTI_MOCK" "$BACKUP_GROUP,$THIRD_GROUP" '{}' 0 "$RATIO_MODEL,$EXPR_MODEL")

find_user() {
  root GET "/api/user/search?keyword=$1" | find_id username "$1"
}
ensure_user() {
  local name=$1 role=$2 id proof=
  id=$(find_user "$name") || return 1
  if [[ $id == 0 ]]; then
    if [[ $role == 10 ]]; then
      proof=$(root POST /api/verify "$(jq -nc --arg p "$ROOT_PASSWORD" \
        '{scope:"admin.user.create",method:"password",password:$p,context:{role:10}}')" | jq -er .proof_token) || return 1
    fi
    request POST /api/user/ "$(jq -nc --arg u "$name" --arg p "$TEST_PASSWORD" --argjson role "$role" \
      '{username:$u,password:$p,role:$role}')" \
      -H "Authorization: Bearer $ROOT_ACCESS" -H "New-Api-User: $ROOT_ID" -H "X-Security-Proof: $proof" >/dev/null || return 1
    id=$(find_user "$name") || return 1
  fi
  [[ $id != 0 ]] || fail "missing user $name after creation"
  printf '%s\n' "$id"
}
fund() {
  local balance
  balance=$(root GET "/api/user/$1" | jq -er .quota)
  if ((balance < 3000000000)); then
    root POST /api/user/manage "$(jq -nc --argjson id "$1" '{id:$id,action:"add_quota",mode:"override",value:3000000000}')" >/dev/null
  fi
}

USER_ID=$(ensure_user "$TEST_USER" 1)
SUB_USER_ID=$(ensure_user "$SUB_USER" 1)
ADMIN_ID=$(ensure_user "$ADMIN_USER" 10)
fund "$USER_ID"
fund "$SUB_USER_ID"
sub=$(root GET "/api/user/$SUB_USER_ID")
if [[ $(jq -r .group <<< "$sub") != t23-subs ]]; then
  root PUT /api/user/ "$(jq -c '{id,username,display_name,email,remark,group:"t23-subs"}' <<< "$sub")" >/dev/null
fi

if [[ $(option_value payment_setting.compliance_confirmed) != true ]]; then
  root POST /api/option/payment_compliance '{"confirmed":true}' >/dev/null
fi
PLAN_ID=$(root GET /api/subscription/admin/plans |
  jq -er '[.[]|.plan|select(.title=="T23 Test Subscription")|.id] | if length>1 then error("duplicate fixture plan") else .[0] // 0 end')
if [[ $PLAN_ID == 0 ]]; then
  PLAN_ID=$(root POST /api/subscription/admin/plans \
    '{"plan":{"title":"T23 Test Subscription","enabled":true,"duration_unit":"month","duration_value":1,"total_amount":300000000}}' | jq -er .id)
fi
subscription_id() {
  root GET "/api/subscription/admin/users/$SUB_USER_ID/subscriptions" |
    jq -er --argjson plan "$PLAN_ID" '[.[]|.subscription|select(.plan_id==$plan and .status=="active")|.id] |
      if length>1 then error("duplicate active subscription") else .[0] // 0 end'
}
SUBSCRIPTION_ID=$(subscription_id)
if [[ $SUBSCRIPTION_ID == 0 ]]; then
  root POST "/api/subscription/admin/users/$SUB_USER_ID/subscriptions" "$(jq -nc --argjson plan "$PLAN_ID" '{plan_id:$plan}')" >/dev/null
  SUBSCRIPTION_ID=$(subscription_id)
  [[ $SUBSCRIPTION_ID != 0 ]] || fail 'missing active subscription after binding'
fi

wallet=$(login "$TEST_USER" "$TEST_PASSWORD" "$USER_COOKIE")
USER_ACCESS=$(jq -er .access_token <<< "$wallet")
sub=$(login "$SUB_USER" "$TEST_PASSWORD" "$SUB_COOKIE")
SUB_ACCESS=$(jq -er .access_token <<< "$sub")

user_api() {
  request "$1" "$2" "${3-}" -H "Authorization: Bearer $ACTOR_ACCESS" -H "New-Api-User: $ACTOR_ID" "${@:4}"
}

ensure_token() {
  local name=$1 group=$2 strategy=$3 limited=$4 id body
  id=$(user_api GET "/api/token/?page_size=100" | find_id name "$name") || return 1
  if [[ $id == 0 ]]; then
    body=$(jq -nc --arg name "$name" --arg group "$group" --arg strategy "$strategy" --argjson limited "$limited" \
      '{name:$name,group:$group,expired_time:-1,unlimited_quota:($limited|not),remain_quota:2000000000,
        cross_group_retry:($group=="auto")} |
       if $group=="auto" then .+{route_strategy:$strategy,auto_groups:["t23-fast","t23-backup"]} else . end')
    user_api POST /api/token/ "$body" >/dev/null || return 1
    id=$(user_api GET "/api/token/?page_size=100" | find_id name "$name") || return 1
  fi
  [[ $id != 0 ]] || fail "missing token $name after creation"
  printf '%s\n' "$id"
}

token_keys() {
  user_api POST /api/token/batch/keys "$(jq -nc '$ARGS.positional | map(tonumber) | {ids:.}' --args "$@")"
}
key() {
  jq -er --arg id "$1" '.keys[$id] | select(type == "string" and length > 0) | "sk-" + ltrimstr("sk-")' <<< "$keys"
}

# PAT plaintext is returned only once. Save it before any later requests, and
# require that the saved ID still exists on reruns. A revoked/missing value
# requires operator cleanup of the named token before it can be recreated.
ensure_pat() {
  local var=$1 name=$2 id saved proof created
  id=$(user_api GET /api/user/access_tokens | find_id name "$name") || return 1
  saved=$(jq -Rn --arg var "$var" '[inputs | select(startswith($var+"=")) | split("=")[1]] | last // ""' -r < "$SEED_ENV")
  if [[ $id != 0 ]]; then
    [[ $saved =~ ^[a-zA-Z0-9_-]+$ ]] || fail "PAT $name exists but its plaintext is absent from $SEED_ENV"
    request GET /api/user/self '' -H "Authorization: Bearer $saved" -H "New-Api-User: $ACTOR_ID" >/dev/null || return 1
    printf '%s\n' "$saved"
    return
  fi
  proof=$(user_api POST /api/verify "$(jq -nc --arg p "$TEST_PASSWORD" \
    '{scope:"access_token.generate",method:"password",password:$p,context:{scopes:["profile:read"],expires_at:0}}')" | jq -er .proof_token) || return 1
  created=$(user_api POST /api/user/access_tokens "$(jq -nc --arg n "$name" '{name:$n,scopes:["profile:read"],expires_at:0}')" \
    -H "X-Security-Proof: $proof" | jq -er .token) || return 1
  [[ $created =~ ^[a-zA-Z0-9_-]+$ ]] || fail 'unexpected PAT format'
  printf '%s=%s\n' "$var" "$created" >> "$SEED_ENV"
  printf '%s\n' "$created"
}

ACTOR_ID=$USER_ID ACTOR_ACCESS=$USER_ACCESS
TOKEN_ID=$(ensure_token t23-limited "$GROUP" '' true)
PRICE_TOKEN_ID=$(ensure_token t23-price auto price false)
BALANCED_TOKEN_ID=$(ensure_token t23-balanced auto balanced false)
AUTO_TOKEN_ID=$(ensure_token t23-auto auto '' false)
keys=$(token_keys "$TOKEN_ID" "$PRICE_TOKEN_ID" "$BALANCED_TOKEN_ID" "$AUTO_TOKEN_ID")
API_KEY=$(key "$TOKEN_ID")
PRICE_KEY=$(key "$PRICE_TOKEN_ID")
BALANCED_KEY=$(key "$BALANCED_TOKEN_ID")
AUTO_KEY=$(key "$AUTO_TOKEN_ID")
PAT=$(ensure_pat PAT t23-pat)

ACTOR_ID=$SUB_USER_ID ACTOR_ACCESS=$SUB_ACCESS
SUB_TOKEN_ID=$(ensure_token t23-subscription "$BACKUP_GROUP" '' false)
keys=$(token_keys "$SUB_TOKEN_ID")
SUB_KEY=$(key "$SUB_TOKEN_ID")
HIDDEN_PAT=$(ensure_pat HIDDEN_PAT t23-hidden-pat)

# Use the ordinary supplier APIs so the same fixture exercises application,
# approval, probing and price history. Restrict HTTP to the test mock host.
merge_option supplier_setting.onboarding '{"applications_enabled":true}'
put_option supplier_setting.channels "$(jq -nc --arg host "$MOCK_HOST" \
  '{types:[1,14,24],allow_http:true,exempt_hosts:[$host]}')"
SUPPLIER_USER_ID=$(ensure_user "$SUPPLIER_USER" 1)
fund "$SUPPLIER_USER_ID"
SUPPLIER_ACCESS=$(login "$SUPPLIER_USER" "$TEST_PASSWORD" "$SUPPLIER_COOKIE" | jq -er .access_token)
ACTOR_ID=$SUPPLIER_USER_ID ACTOR_ACCESS=$SUPPLIER_ACCESS

application=$(ALLOW_MISSING_APPLICATION=true user_api GET /api/supplier/application)
case $(jq -r .status <<< "$application") in
  null|rejected)
    application=$(user_api POST /api/supplier/apply \
      '{"display_name":"T34 Supplier","contact":"t34@example.test"}')
    ;;
esac
SUPPLIER_ID=$(jq -er .id <<< "$application")
case $(jq -r .status <<< "$application") in
  pending)
    # An empty group name lets the gateway allocate its canonical sup-<id> group.
    application=$(root POST "/api/admin/suppliers/$SUPPLIER_ID/approve" \
      '{"review_note":"T34 test fixture","ratio_min":0.001,"ratio_max":3}')
    ;;
  suspended)
    application=$(root POST "/api/admin/suppliers/$SUPPLIER_ID/resume")
    ;;
esac
jq -e '.status == "active"' <<< "$application" >/dev/null || fail 'supplier fixture is not active'
SUPPLIER_GROUP=$(jq -er '.group_name | select(length > 0)' <<< "$application")
user_api GET /api/supplier/self >/dev/null

supplier_channels=$(user_api GET '/api/supplier/channels?page_size=100')
SUPPLIER_CHANNEL_ID=$(find_id name "$SUPPLIER_MOCK" <<< "$supplier_channels")
supplier_channel=$(jq -nc --arg n "$SUPPLIER_MOCK" --arg base "$MOCK_BASE/s/$SUPPLIER_MOCK" \
  --arg key "$SUPPLIER_MOCK_KEY" --arg model "$MODEL" \
  '{name:$n,type:1,base_url:$base,key:$key,models:$model}')
if [[ $SUPPLIER_CHANNEL_ID == 0 ]]; then
  saved_channel=$(user_api POST /api/supplier/channels "$supplier_channel")
  SUPPLIER_CHANNEL_ID=$(jq -er .id <<< "$saved_channel")
  jq -e '.status == 2' <<< "$saved_channel" >/dev/null
else
  saved_channel=$(user_api GET "/api/supplier/channels/$SUPPLIER_CHANNEL_ID")
  if ! jq -e --argjson desired "$supplier_channel" \
    '. as $actual | all(($desired|keys[]) | select(. != "key"); $actual[.] == $desired[.])' \
    <<< "$saved_channel" >/dev/null; then
    saved_channel=$(user_api PUT "/api/supplier/channels/$SUPPLIER_CHANNEL_ID" "$supplier_channel")
  fi
fi
if jq -e '.supplier_admin_disabled' <<< "$saved_channel" >/dev/null; then
  root POST "/api/channel/$SUPPLIER_CHANNEL_ID/status" '{"status":1}' >/dev/null
  saved_channel=$(user_api GET "/api/supplier/channels/$SUPPLIER_CHANNEL_ID")
fi
if [[ $(jq -r .status <<< "$saved_channel") != 1 ]]; then
  user_api POST "/api/supplier/channels/$SUPPLIER_CHANNEL_ID/enable" | jq -e '.status == 1' >/dev/null
fi

supplier_pricing=$(user_api GET /api/supplier/pricing)
if ! jq -e --arg m "$MODEL" --argjson r "$SUPPLIER_RATIO" \
  'any(.[]; .model_name == $m and .model_ratio == $r)' <<< "$supplier_pricing" >/dev/null; then
  user_api PUT /api/supplier/pricing "$(jq -nc --arg m "$MODEL" --argjson r "$SUPPLIER_RATIO" \
    '{ratios:{($m):$r}}')" >/dev/null
fi
user_api GET /api/supplier/pricing | jq -e --arg m "$MODEL" --argjson r "$SUPPLIER_RATIO" \
  'any(.[]; .model_name == $m and .current_ratio == $r)' >/dev/null

SUPPLIER_OTHER_TOKEN_ID=$(ensure_token t34-other "$SUPPLIER_GROUP" '' false)
keys=$(token_keys "$SUPPLIER_OTHER_TOKEN_ID")
SUPPLIER_OTHER_KEY=$(key "$SUPPLIER_OTHER_TOKEN_ID")
ACTOR_ID=$USER_ID ACTOR_ACCESS=$USER_ACCESS
SUPPLIER_TOKEN_ID=$(ensure_token t34-supplier "$SUPPLIER_GROUP" '' false)
keys=$(token_keys "$SUPPLIER_TOKEN_ID")
SUPPLIER_KEY=$(key "$SUPPLIER_TOKEN_ID")
printf 'Seeded supplier fixture IDs: supplier=%s channel=%s tokens=%s,%s\n' \
  "$SUPPLIER_ID" "$SUPPLIER_CHANNEL_ID" "$SUPPLIER_TOKEN_ID" "$SUPPLIER_OTHER_TOKEN_ID"

# Bash %q makes this a sourceable file even when paths contain whitespace.
for name in MODEL VARIANT RATIO_MODEL EXPR_MODEL GROUP SUPPLIER BACKUP_GROUP THIRD_GROUP \
  TEST_USER SUB_USER ADMIN_USER USER_ID SUB_USER_ID ADMIN_ID TOKEN_ID PRICE_TOKEN_ID BALANCED_TOKEN_ID \
  AUTO_TOKEN_ID SUB_TOKEN_ID CHANNEL_ID BACKUP_CHANNEL_ID THIRD_CHANNEL_ID MULTI_CHANNEL_ID \
  API_KEY PRICE_KEY BALANCED_KEY AUTO_KEY SUB_KEY PAT HIDDEN_PAT PLAN_ID SUBSCRIPTION_ID \
  ROOT_NAME ROOT_COOKIE USER_COOKIE SUB_COOKIE ROOT_ACCESS USER_ACCESS SUB_ACCESS ROOT_ID \
  PRIMARY_MOCK BACKUP_MOCK THIRD_MOCK MULTI_MOCK MOCK_BASE MOCK_HOST \
  SUPPLIER_USER SUPPLIER_USER_ID SUPPLIER_COOKIE SUPPLIER_ACCESS SUPPLIER_ID SUPPLIER_GROUP \
  SUPPLIER_MOCK SUPPLIER_MOCK_KEY SUPPLIER_CHANNEL_ID SUPPLIER_RATIO SUPPLIER_TOKEN_ID SUPPLIER_KEY \
  SUPPLIER_OTHER_TOKEN_ID SUPPLIER_OTHER_KEY; do
  printf '%s=%q\n' "$name" "${!name}"
done > "$SEED_ENV"
printf 'Seeded fixture IDs: users=%s,%s,%s channels=%s,%s,%s,%s tokens=%s,%s,%s,%s,%s plan=%s subscription=%s\n' \
  "$USER_ID" "$SUB_USER_ID" "$ADMIN_ID" "$CHANNEL_ID" "$BACKUP_CHANNEL_ID" "$THIRD_CHANNEL_ID" "$MULTI_CHANNEL_ID" \
  "$TOKEN_ID" "$PRICE_TOKEN_ID" "$BALANCED_TOKEN_ID" "$AUTO_TOKEN_ID" "$SUB_TOKEN_ID" "$PLAN_ID" "$SUBSCRIPTION_ID"
