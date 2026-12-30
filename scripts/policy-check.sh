#!/usr/bin/env bash
set -euo pipefail

if [[ "$#" -lt 1 ]]; then
  printf 'usage: %s <plan.json>...\n' "${BASH_SOURCE[0]}" >&2
  exit 2
fi

evaluate() {
  local plan="$1"
  jq -s -r -f /dev/stdin "$plan" <<'JQ'
def allow:
  ["aws_lambda_function","aws_lambda_function_event_invoke_config","aws_scheduler_schedule","aws_dynamodb_table","aws_iam_role","aws_iam_role_policy","aws_cloudwatch_log_group","aws_budgets_budget","aws_iam_openid_connect_provider"];

def exception_actions: ["freetier:GetFreeTierUsage"];

def log_stream_actions: ["logs:CreateLogStream","logs:PutLogEvents"];

def denied:
  . as $t
  | if (allow | index($t)) != null then null
    elif ($t | startswith("aws_eks")) then "EKS"
    elif ($t | startswith("aws_nat")) then "NAT gateways"
    elif ($t | startswith("aws_eip")) then "Elastic IPs"
    elif (($t | startswith("aws_db_")) or ($t | startswith("aws_rds"))) then "RDS"
    elif (($t | startswith("aws_lb")) or ($t | startswith("aws_alb")) or ($t | startswith("aws_elb"))) then "load balancers"
    elif ($t == "aws_lambda_provisioned_concurrency_config") then "provisioned concurrency"
    elif ($t == "aws_lambda_function_url") then "function URL"
    elif ($t == "aws_appautoscaling_target") then "autoscaling target"
    elif ($t | startswith("aws_appautoscaling")) then "autoscaling policy"
    elif ($t == "aws_cloudwatch_log_metric_filter") then "custom metric"
    elif ($t == "aws_cloudwatch_dashboard") then "dashboard"
    elif (($t | startswith("aws_cloudwatch_metric_alarm")) or ($t | startswith("aws_cloudwatch_composite_alarm"))) then "alarm"
    elif ($t | endswith("_policy_attachment")) then "policy attachment"
    elif ($t == "aws_budgets_budget_action") then "budget actions"
    else "resource type denied"
    end;

def unk($u; $path):
  if $u == true then true
  else
    (reduce $path[] as $k ($u;
      if . == true then true
      elif type == "object" then (if ($k | type) == "string" then (.[$k] // false) else false end)
      elif type == "array" then (if ($k | type) == "number" then (.[$k] // false) else false end)
      else false end)) == true
  end;

def first($v):
  if ($v | type) == "array" then ($v[0] // {}) else {} end;

def elems($a; $u; $k):
  (($a // {})[$k] // []) as $vs
  | ((if ($u | type) == "object" then $u else {} end)[$k] // false) as $us
  | range(0; $vs | length) as $i
  | { v: ($vs[$i] // {}), u: (if ($us | type) == "array" then ($us[$i] // {}) else {} end) };

def rate_seconds:
  . as $e
  | if ($e | type) != "string" then null
    elif ($e | test("^rate\\([0-9]+ (second|seconds|minute|minutes|hour|hours|day|days)\\)$") | not) then null
    else
      ($e | capture("^rate\\((?<n>[0-9]+) (?<u>second|seconds|minute|minutes|hour|hours|day|days)\\)$")) as $m
      | ($m.n | tonumber) as $n
      | (if ($m.u == "second" or $m.u == "seconds") then 1
         elif ($m.u == "minute" or $m.u == "minutes") then 60
         elif ($m.u == "hour" or $m.u == "hours") then 3600
         else 86400 end) as $mult
      | $n * $mult
    end;

def rate_ok: (rate_seconds) as $s | if $s == null then false else $s >= 60 end;

def principal_values($p):
  if $p == null then empty
  elif ($p | type) == "object" then ($p | to_entries[] | .value | if type == "array" then .[] else . end)
  elif ($p | type) == "array" then $p[]
  else $p end;

def wildcard_principal($p):
  any(principal_values($p); . == "*");

def passed_to_service($s):
  ([ (($s.Condition // {})
       | select(type == "object")
       | to_entries[]
       | (.value // {})
       | select(type == "object")
       | to_entries[]
       | select((.key | ascii_downcase) == "iam:passedtoservice")
       | .value
       | if type == "array" then .[] else . end
       | select(type == "string" and . != "")) ] | length) > 0;

def iam_write_action($a):
  ($a | type) == "string" and ($a | ascii_downcase | test("^iam:(create|put|attach|delete|update|tag|untag)"));

def log_stream_resource($r):
  ($r | type) == "string" and ($r | test("^arn:[^:]+:logs:[^:]*:[0-9]{12}:log-group:[^*]+:\\*$"));

def log_stream_exception($actions; $resources):
  (($actions | length) > 0)
  and all($actions[]; . as $a | (log_stream_actions | index($a)) != null)
  and (($resources | length) > 0)
  and all($resources[]; . as $r | log_stream_resource($r));

def iamcheck($p):
  if ($p | type) != "string" then []
  else
    ($p | fromjson? // null) as $doc
    | if $doc == null then []
      elif ($doc | type) != "object" then ["invalid IAM policy"]
      else
        [ (($doc.Statement // []) | if type == "array" then .[] else . end)
          | if type != "object" then "invalid IAM statement"
            else
              . as $s
              | (($s.Action // []) | if type == "array" then . else [.] end) as $actions
              | (($s.Resource // []) | if type == "array" then . else [.] end) as $resources
              | (if any($actions[]; type == "string" and contains("*")) then "wildcard IAM action" else empty end),
                (if any($resources[]; type == "string" and contains("*")) then
                   (if (($actions | length) > 0) and all($actions[]; . as $a | (exception_actions | index($a)) != null) then empty
                    elif log_stream_exception($actions; $resources) then empty
                    else "wildcard IAM resource" end)
                 else empty end),
                (if wildcard_principal($s.Principal // null) then "wildcard IAM principal" else empty end),
                (if ($s.NotAction // null) != null then "NotAction prohibited" else empty end),
                (if ($s.NotResource // null) != null then "NotResource prohibited" else empty end),
                (if ($s.NotPrincipal // null) != null then "NotPrincipal prohibited" else empty end),
                (if any($actions[]; iam_write_action(.)) then "IAM write action prohibited" else empty end),
                (if any($actions[]; type == "string" and (ascii_downcase == "iam:passrole")) and (passed_to_service($s) | not) then "iam:PassRole requires iam:PassedToService" else empty end)
            end
        ]
      end
  end;

def target_arn_ok($arn; $unknown; $funcs):
  if $unknown then true
  elif ($arn | type) != "string" then false
  else
    any($funcs[];
      . as $f
      | if $f.arn != null then $arn == $f.arn
        elif $f.name == null then false
        else
          ($arn | split(":")) as $p
          | (($p | length) >= 7)
            and ($p[0] == "arn")
            and ($p[2] == "lambda")
            and ($p[5] == "function")
            and ($p[6] == $f.name)
        end)
  end;

def valuechecks($a; $u; $funcs; $inline):
  . as $t
  | if $t == "aws_lambda_function" then
      [ (if (unk($u; ["architectures"]) or unk($u; ["architectures", 0])) then "unknown architectures"
         elif (($a.architectures // []) != ["arm64"]) then "architectures must be arm64" else empty end),
        (if unk($u; ["memory_size"]) then "unknown memory_size"
         elif (($a.memory_size // 0) > 256) then "memory_size must be at most 256" else empty end),
        (if unk($u; ["timeout"]) then "unknown timeout"
         elif (($a.timeout // 0) > 15) then "timeout must be at most 15" else empty end),
        (if unk($u; ["vpc_config"]) then "unknown vpc_config"
         elif (($a.vpc_config // []) | length > 0) then "vpc_config prohibited" else empty end),
        (if (unk($u; ["ephemeral_storage"]) or unk($u; ["ephemeral_storage", 0, "size"])) then "unknown ephemeral_storage"
         elif (((($a.ephemeral_storage // [{}])[0]).size // 512) > 512) then "ephemeral storage must be at most 512" else empty end),
        (if unk($u; ["reserved_concurrent_executions"]) then "unknown reserved_concurrent_executions"
         elif (($a.reserved_concurrent_executions // -1) > 1) then "reserved_concurrent_executions must be at most 1" else empty end),
        (if unk($u; ["kms_key_arn"]) then "unknown kms_key_arn"
         elif (($a.kms_key_arn // "") != "") then "customer KMS key prohibited" else empty end),
        (if (($a.dead_letter_config // []) | length) > 0 then "dead-letter config prohibited" else empty end),
        (elems($a; $u; "tracing_config")
         | if (.u.mode // false) == true then "unknown tracing_config"
           elif ((.v.mode // "") == "Active") then "tracing mode must not be Active" else empty end) ]
    elif $t == "aws_lambda_function_event_invoke_config" then
      [ (if unk($u; ["maximum_retry_attempts"]) then "unknown maximum_retry_attempts"
         elif (($a.maximum_retry_attempts // null) != 0) then "maximum_retry_attempts must be zero" else empty end),
        (if unk($u; ["maximum_event_age_in_seconds"]) then "unknown maximum_event_age_in_seconds"
         elif (($a.maximum_event_age_in_seconds // null) == null) or (($a.maximum_event_age_in_seconds // 0) > 60) then "maximum_event_age_in_seconds must be at most 60" else empty end),
        (if (($a.destination_config // []) | length) > 0 then "async destination prohibited" else empty end) ]
    elif $t == "aws_scheduler_schedule" then
      [ (if unk($u; ["schedule_expression"]) then "unknown schedule_expression"
         elif (($a.schedule_expression | rate_ok) | not) then "schedule rate must be at least one minute" else empty end),
        (if unk($u; ["target"]) then "unknown target" else empty end) ]
      + [ (($a.target // []) | to_entries[])
          | .key as $i
          | .value as $tg
          | ((if ($u | type) == "object" then ($u.target // []) else [] end) | if type == "array" then (.[$i] // {}) else {} end) as $tu
          | first($tg.retry_policy) as $rp
          | first($tu.retry_policy) as $rpu
          | (if ($rpu.maximum_retry_attempts // false) == true then "unknown target"
             elif ($rp.maximum_retry_attempts // null) != 0 then "scheduler retries must be zero" else empty end),
            (if ($rpu.maximum_event_age_in_seconds // false) == true then "unknown target"
             elif (($rp.maximum_event_age_in_seconds // null) == null) or (($rp.maximum_event_age_in_seconds // 0) > 60) then "scheduler maximum_event_age_in_seconds must be at most 60" else empty end),
            (if (($tg.dead_letter_config // []) | length) > 0 then "dead-letter config prohibited" else empty end),
            (if (target_arn_ok(($tg.arn // null); (($tu.arn // false) == true); $funcs) | not) then "schedule target must be the plan function" else empty end) ]
    elif $t == "aws_dynamodb_table" then
      [ (if unk($u; ["billing_mode"]) then "unknown billing_mode"
         elif (($a.billing_mode // "PROVISIONED") != "PROVISIONED") then "billing_mode must be PROVISIONED" else empty end),
        (if unk($u; ["read_capacity"]) then "unknown read_capacity"
         elif (($a.read_capacity // 0) > 10) then "read_capacity must be at most 10" else empty end),
        (if unk($u; ["write_capacity"]) then "unknown write_capacity"
         elif (($a.write_capacity // 0) > 15) then "write_capacity must be at most 15" else empty end),
        (if unk($u; ["global_secondary_index"]) then "unknown global_secondary_index"
         elif (($a.global_secondary_index // []) | length > 0) then "global_secondary_index prohibited" else empty end),
        (if unk($u; ["local_secondary_index"]) then "unknown local_secondary_index"
         elif (($a.local_secondary_index // []) | length > 0) then "local_secondary_index prohibited" else empty end),
        (if unk($u; ["stream_enabled"]) then "unknown stream_enabled"
         elif (($a.stream_enabled // false) == true) then "stream_enabled must be false" else empty end),
        (if unk($u; ["replica"]) then "unknown replica"
         elif (($a.replica // []) | length > 0) then "replica prohibited" else empty end),
        (if (unk($u; ["point_in_time_recovery"]) or unk($u; ["point_in_time_recovery", 0, "enabled"])) then "unknown point_in_time_recovery"
         elif any(($a.point_in_time_recovery // [])[]; (.enabled // false) == true) then "point_in_time_recovery prohibited" else empty end),
        (if unk($u; ["hash_key"]) then "unknown hash_key"
         elif (($a.hash_key // "") != "PK") then "hash_key must be PK" else empty end),
        (if unk($u; ["range_key"]) then "unknown range_key"
         elif (($a.range_key // "") != "SK") then "range_key must be SK" else empty end),
        (if (unk($u; ["ttl"]) or unk($u; ["ttl", 0, "attribute_name"])) then "unknown ttl"
         elif ((first($a.ttl).attribute_name // "") != "ttl") then "ttl attribute_name must be ttl" else empty end),
        (if unk($u; ["table_class"]) then "unknown table_class"
         elif (($a.table_class // "STANDARD") != "STANDARD") then "table_class must be STANDARD" else empty end),
        (elems($a; $u; "server_side_encryption")
         | if (.u.kms_key_arn // false) == true then "unknown kms_key_arn"
           elif ((.v.kms_key_arn // "") != "") then "customer KMS key prohibited" else empty end) ]
    elif $t == "aws_cloudwatch_log_group" then
      [ (if unk($u; ["retention_in_days"]) then "unknown retention_in_days"
         elif ((($a.retention_in_days // 0) < 1) or (($a.retention_in_days // 0) > 7)) then "retention_in_days must be between 1 and 7" else empty end),
        (if unk($u; ["kms_key_id"]) then "unknown kms_key_id"
         elif (($a.kms_key_id // "") != "") then "customer KMS key prohibited" else empty end) ]
    elif $t == "aws_budgets_budget" then
      [ (if unk($u; ["limit_amount"]) then "unknown limit_amount"
         elif (($a.budget_type // "") == "COST") and ((($a.limit_amount // "0") | tostring | tonumber? // 0) > 5) then "cost budget limit must be at most 5" else empty end) ]
    elif $t == "aws_iam_role_policy" then
      (if unk($u; ["policy"]) then ["unknown policy"] else iamcheck($a.policy) end)
    elif $t == "aws_iam_role" then
      (if unk($u; ["assume_role_policy"]) then ["unknown assume_role_policy"] else iamcheck($a.assume_role_policy) end)
      + [ (if (($a.managed_policy_arns // []) | length) > 0 then "managed_policy_arns prohibited" else empty end),
          (if ([ ($a.inline_policy // [])[] | "\($a.name // "")/\(.name // "")" ] - $inline | length) > 0 then "inline_policy prohibited" else empty end) ]
    else [] end;

def rccheck($funcs; $inline):
  .type as $t
  | (.change // {}) as $c
  | ($c.actions // []) as $actions
  | ($c.after // null) as $a
  | ($c.after_unknown // false) as $u
  | if ($t | type) != "string" then ["empty or invalid plan"]
    else
      ($t | denied) as $d
      | if $d != null then [$d]
        else
          [ (if ($actions | index("delete")) != null then "delete or replace" else empty end) ]
          + (if $u == true then ["unknown after"] else ($t | valuechecks($a; $u; $funcs; $inline)) end)
        end
    end;

def rcchecks:
  . as $rcs
  | [ $rcs[] | select(.type == "aws_lambda_function") | (.change.after // {}) | { name: (.function_name // null), arn: (.arn // null) } ] as $funcs
  | ([$rcs[] | select(.type == "aws_lambda_function_event_invoke_config")] | length) as $configs
  | [ $rcs[] | select(.type == "aws_iam_role_policy") | (.change.after // {}) | select((.role // "") != "" and (.name // "") != "") | "\(.role)/\(.name)" ] as $inline
  | [ ($rcs[] | rccheck($funcs; $inline) | .[]) ]
    + [ (if ([$rcs[] | select(.type == "aws_dynamodb_table")] | length) > 1 then "more than one table" else empty end),
        (if ([$rcs[] | select(.type == "aws_scheduler_schedule")] | length) > 1 then "more than one schedule" else empty end),
        (if ([$rcs[] | select(.type == "aws_lambda_function")] | length) > 1 then "more than one function" else empty end),
        (if ([$rcs[] | select(.type == "aws_cloudwatch_log_group")] | length) > 1 then "more than one log group" else empty end),
        (if ([$rcs[] | select(.type == "aws_budgets_budget")] | length) > 2 then "more than two budgets" else empty end),
        (if ((($funcs | length) > 0) and ($configs != 1)) or ($configs > 1) then "function must have exactly one event invoke config" else empty end) ];

def plancheck:
  if type != "object" then ["empty or invalid plan"]
  elif ((.resource_changes // null) | type) != "array" then ["empty or invalid plan"]
  elif (.resource_changes | length) == 0 then ["empty or invalid plan"]
  elif any(.resource_changes[]; type != "object") then ["empty or invalid plan"]
  else (.resource_changes | rcchecks) end;

if length != 1 then "empty or invalid plan" else (.[0] | plancheck | .[]) end
JQ
}

totals() {
  jq -s -r -f /dev/stdin "$@" <<'JQ'
[ .[]
  | select(type == "object")
  | (.resource_changes // [])
  | select(type == "array")
  | .[]
  | select(type == "object" and .type == "aws_dynamodb_table")
  | (.change.after // {})
  | { r: (.read_capacity // 0), w: (.write_capacity // 0) } ] as $t
| [ (if (([$t[].r] | add) // 0) > 20 then "combined read_capacity must be at most 20" else empty end),
    (if (([$t[].w] | add) // 0) > 20 then "combined write_capacity must be at most 20" else empty end) ]
| .[]
JQ
}

status=0
for plan in "$@"; do
  if ! violations="$(evaluate "$plan" 2>&1)"; then
    printf '%s: invalid plan JSON\n' "$plan"
    status=1
    continue
  fi
  if [[ -n "$violations" ]]; then
    while IFS= read -r line; do
      printf '%s: %s\n' "$plan" "$line"
    done <<< "$violations"
    status=1
  fi
done

if [[ "$#" -gt 1 ]]; then
  if ! combined="$(totals "$@" 2>&1)"; then
    printf 'combined: invalid plan JSON\n'
    status=1
  elif [[ -n "$combined" ]]; then
    while IFS= read -r line; do
      printf 'combined: %s\n' "$line"
    done <<< "$combined"
    status=1
  fi
fi
exit "$status"
