#!/usr/bin/env bash
set -euo pipefail

if [ "$#" -lt 1 ]; then
  printf 'usage: %s <plan.json>...\n' "${BASH_SOURCE[0]}" >&2
  exit 2
fi

evaluate() {
  jq -r -f /dev/stdin "$1" <<'JQ'
def allow:
  ["aws_lambda_function","aws_lambda_function_event_invoke_config","aws_scheduler_schedule","aws_dynamodb_table","aws_iam_role","aws_iam_role_policy","aws_cloudwatch_log_group","aws_budgets_budget","aws_iam_openid_connect_provider"];

def exception_actions: ["freetier:GetFreeTierUsage"];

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

def iamcheck($p):
  if ($p | type) != "string" then []
  else
    ($p | fromjson? // null) as $doc
    | if $doc == null then []
      else
        [ (($doc.Statement // []) | if type == "array" then .[] else . end)
          | . as $s
          | (($s.Action // []) | if type == "array" then . else [.] end) as $actions
          | (($s.Resource // []) | if type == "array" then . else [.] end) as $resources
          | (if any($actions[]; type == "string" and contains("*")) then "wildcard IAM action" else empty end),
            (if any($resources[]; type == "string" and contains("*")) then
               (if all($actions[]; . as $a | (exception_actions | index($a)) != null) then empty else "wildcard IAM resource" end)
             else empty end)
        ]
      end
  end;

def valuechecks($a; $u):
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
         elif (((($a.ephemeral_storage // [{}])[0]).size // 512) > 512) then "ephemeral storage must be at most 512" else empty end) ]
    elif $t == "aws_lambda_function_event_invoke_config" then
      [ (if unk($u; ["maximum_retry_attempts"]) then "unknown maximum_retry_attempts"
         elif (($a.maximum_retry_attempts // 0) > 0) then "maximum_retry_attempts must be zero" else empty end) ]
    elif $t == "aws_scheduler_schedule" then
      [ (if unk($u; ["schedule_expression"]) then "unknown schedule_expression"
         elif (($a.schedule_expression | rate_ok) | not) then "schedule rate must be at least one minute" else empty end),
        (if (unk($u; ["target"]) or unk($u; ["target", 0, "retry_policy", 0, "maximum_retry_attempts"])) then "unknown target"
         elif any(($a.target // [])[]; (((.retry_policy // [{}])[0]).maximum_retry_attempts // 0) > 0) then "scheduler retries must be zero" else empty end) ]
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
         elif any(($a.point_in_time_recovery // [])[]; (.enabled // false) == true) then "point_in_time_recovery prohibited" else empty end) ]
    elif $t == "aws_cloudwatch_log_group" then
      [ (if unk($u; ["retention_in_days"]) then "unknown retention_in_days"
         elif ((($a.retention_in_days // 0) < 1) or (($a.retention_in_days // 0) > 7)) then "retention_in_days must be between 1 and 7" else empty end) ]
    elif $t == "aws_iam_role_policy" then
      (if unk($u; ["policy"]) then ["unknown policy"] else iamcheck($a.policy) end)
    elif $t == "aws_iam_role" then
      (if unk($u; ["assume_role_policy"]) then ["unknown assume_role_policy"] else iamcheck($a.assume_role_policy) end)
    else [] end;

def rccheck:
  .type as $t
  | (.change // {}) as $c
  | ($c.actions // []) as $actions
  | ($c.after // null) as $a
  | ($c.after_unknown // false) as $u
  | ($t | denied) as $d
  | if $d != null then [$d]
    else
      [ (if ($actions | index("delete")) != null then "delete or replace" else empty end) ]
      + (if $u == true then ["unknown after"] else ($t | valuechecks($a; $u)) end)
    end;

(.resource_changes // []) as $rcs
| [ ($rcs[] | rccheck | .[]),
    (if ([$rcs[] | select(.type == "aws_dynamodb_table")] | length) > 1 then "more than one table" else empty end),
    (if ([$rcs[] | select(.type == "aws_scheduler_schedule")] | length) > 1 then "more than one schedule" else empty end),
    (if ([$rcs[] | select(.type == "aws_budgets_budget")] | length) > 2 then "more than two budgets" else empty end) ]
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
  if [ -n "$violations" ]; then
    while IFS= read -r line; do
      printf '%s: %s\n' "$plan" "$line"
    done <<< "$violations"
    status=1
  fi
done
exit "$status"
