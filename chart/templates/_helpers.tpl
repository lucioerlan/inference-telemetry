{{- define "it.selector" -}}
app.kubernetes.io/name: inference-telemetry
app.kubernetes.io/instance: {{ .Release.Name | quote }}
{{- end -}}
{{- define "it.secure" -}}
allowPrivilegeEscalation: false
readOnlyRootFilesystem: true
capabilities:
  drop: ["ALL"]
{{- end -}}
