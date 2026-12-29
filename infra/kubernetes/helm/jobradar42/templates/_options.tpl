{{- define "jobradar42.metricsEnabled" -}}
{{- if dig "metrics" "enabled" false .Values.config -}}true{{- end -}}
{{- end -}}

{{- define "jobradar42.metricsListen" -}}
{{- dig "metrics" "listen" "0.0.0.0:9090" .Values.config -}}
{{- end -}}

{{- define "jobradar42.metricsPort" -}}
{{- include "jobradar42.metricsListen" . | regexFind "[0-9]+$" -}}
{{- end -}}

{{- define "jobradar42.postgresEnabled" -}}
{{- if eq (dig "storage" "driver" "" .Values.config) "postgres" -}}true{{- end -}}
{{- end -}}

{{- define "jobradar42.aiEnabled" -}}
{{- if dig "ai" "enabled" false .Values.config -}}true{{- end -}}
{{- end -}}

{{- define "jobradar42.podPeer" -}}
- podSelector:
    matchLabels:
      {{- toYaml .podLabels | nindent 6 }}
  {{- with .namespaceLabels }}
  namespaceSelector:
    matchLabels:
      {{- toYaml . | nindent 6 }}
  {{- end }}
{{- end -}}

{{- define "jobradar42.validate" -}}
{{- $config := .Values.config -}}
{{- $telegram := $config.telegram | default dict -}}
{{- $users := $config.users | default list -}}
{{- if and (include "jobradar42.metricsEnabled" .) (ne .Values.mode "server") -}}
{{- fail "config.metrics.enabled needs mode server: a CronJob pod has no long-lived listener to scrape" -}}
{{- end -}}
{{- if include "jobradar42.postgresEnabled" . -}}
{{- if not (and .Values.postgres.secretName .Values.postgres.secretKey) -}}
{{- fail "config.storage.driver postgres needs postgres.secretName and postgres.secretKey, naming an existing Secret that holds the DSN" -}}
{{- end -}}
{{- if not (or .Values.postgres.egress.podLabels .Values.postgres.egress.cidr) -}}
{{- fail "config.storage.driver postgres needs postgres.egress.podLabels or postgres.egress.cidr: the default-deny NetworkPolicy blocks the database otherwise" -}}
{{- end -}}
{{- end -}}
{{- if include "jobradar42.aiEnabled" . -}}
{{- if not (and $config.ai.base_url $config.ai.model) -}}
{{- fail "config.ai.enabled needs config.ai.base_url and config.ai.model" -}}
{{- end -}}
{{- if not $config.ai.allow_remote -}}
{{- $octet := "(25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9]?[0-9])" -}}
{{- $private := printf "^(10(\\.%[1]s){3}|172\\.(1[6-9]|2[0-9]|3[01])(\\.%[1]s){2}|192\\.168(\\.%[1]s){2}|f[cd][0-9a-f]{2}:[0-9a-f:]+)$" $octet -}}
{{- if not (regexMatch $private (lower (urlParse $config.ai.base_url).hostname)) -}}
{{- fail "config.ai.base_url must use a private IP address, for example the fixed ClusterIP of the model Service: the binary refuses DNS names unless config.ai.allow_remote is true, and loopback is the pod itself" -}}
{{- end -}}
{{- end -}}
{{- $resources := list -}}
{{- range (dig "governor" "limits" list $config) -}}
{{- $resources = append $resources .resource -}}
{{- end -}}
{{- if not (has "inference_operations" $resources) -}}
{{- fail "config.ai.enabled needs a governor limit for inference_operations in config.governor.limits" -}}
{{- end -}}
{{- if not .Values.ai.egress.podLabels -}}
{{- fail "config.ai.enabled needs ai.egress.podLabels: the default-deny NetworkPolicy blocks the model server otherwise" -}}
{{- end -}}
{{- end -}}
{{- $allowed := list -}}
{{- range $telegram.allowed_user_ids -}}
{{- $allowed = append $allowed (int64 . | toString) -}}
{{- end -}}
{{- $admins := $telegram.admin_user_ids | default list -}}
{{- $hasAdmin := gt (len $admins) 0 -}}
{{- range $users -}}
{{- if not $telegram.allowed_user_ids -}}
{{- $allowed = append $allowed .telegram_user_id -}}
{{- end -}}
{{- if eq .role "admin" -}}
{{- $hasAdmin = true -}}
{{- end -}}
{{- end -}}
{{- range $admins -}}
{{- if not (has (int64 . | toString) $allowed) -}}
{{- fail (printf "config.telegram.admin_user_ids: %d must also be in config.telegram.allowed_user_ids" (int64 .)) -}}
{{- end -}}
{{- end -}}
{{- $discovery := $config.source_discovery | default dict -}}
{{- if and $discovery.enabled (not $discovery.auto_activate) (not $hasAdmin) -}}
{{- fail "config.source_discovery.enabled needs an admin to approve candidates: set config.telegram.admin_user_ids or a user with role admin, or set config.source_discovery.auto_activate" -}}
{{- end -}}
{{- end -}}
