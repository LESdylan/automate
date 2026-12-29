{{- define "jobradar42.backendPodSpec" -}}
serviceAccountName: {{ include "jobradar42.serviceAccountName" .root }}
automountServiceAccountToken: false
securityContext:
  {{- toYaml .root.Values.podSecurityContext | nindent 2 }}
terminationGracePeriodSeconds: {{ .root.Values.terminationGracePeriodSeconds }}
containers:
  - name: jobradar
    image: {{ include "jobradar42.image" .root }}
    imagePullPolicy: {{ .root.Values.image.pullPolicy }}
    args:
      - {{ .command }}
    env:
      - name: JOBRADAR_CONFIG
        value: /etc/jobradar/jobradar.json
      - name: JOBRADAR_TELEGRAM_TOKEN
        valueFrom:
          secretKeyRef:
            name: {{ .root.Values.telegram.secretName }}
            key: {{ .root.Values.telegram.secretKey }}
    {{- if eq .command "serve" }}
    ports:
      - name: http
        containerPort: {{ .root.Values.service.port }}
        protocol: TCP
    readinessProbe:
      exec:
        command:
          - /jobradar
          - health
      {{- toYaml .root.Values.server.readinessProbe | nindent 6 }}
    livenessProbe:
      exec:
        command:
          - /jobradar
          - health
      {{- toYaml .root.Values.server.livenessProbe | nindent 6 }}
    {{- end }}
    resources:
      {{- toYaml .root.Values.resources | nindent 6 }}
    securityContext:
      {{- toYaml .root.Values.securityContext | nindent 6 }}
    volumeMounts:
      - name: data
        mountPath: /data
      - name: config
        mountPath: /etc/jobradar
        readOnly: true
      - name: tmp
        mountPath: /tmp
volumes:
  - name: data
    persistentVolumeClaim:
      claimName: {{ include "jobradar42.fullname" .root }}
  - name: config
    configMap:
      name: {{ include "jobradar42.fullname" .root }}
  - name: tmp
    emptyDir: {}
{{- end -}}
