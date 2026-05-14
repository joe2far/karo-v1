{{/*
Common labels for every object in the sample-team chart.
*/}}
{{- define "sample-team.labels" -}}
app.kubernetes.io/name: sample-team
app.kubernetes.io/instance: {{ .Release.Name }}
app.kubernetes.io/managed-by: helm
app.kubernetes.io/part-of: karo
{{- end -}}
