{{- define "ragmux.name" -}}
{{- default .Chart.Name .Values.nameOverride | trunc 63 | trimSuffix "-" }}
{{- end }}

{{- define "ragmux.fullname" -}}
{{- if .Values.fullnameOverride }}
{{- .Values.fullnameOverride | trunc 63 | trimSuffix "-" }}
{{- else }}
{{- $name := default .Chart.Name .Values.nameOverride }}
{{- if contains $name .Release.Name }}
{{- .Release.Name | trunc 63 | trimSuffix "-" }}
{{- else }}
{{- printf "%s-%s" .Release.Name $name | trunc 63 | trimSuffix "-" }}
{{- end }}
{{- end }}
{{- end }}

{{- define "ragmux.selectorLabels" -}}
app.kubernetes.io/name: {{ include "ragmux.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end }}

{{- define "ragmux.labels" -}}
helm.sh/chart: {{ printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" | trunc 63 | trimSuffix "-" }}
{{ include "ragmux.selectorLabels" . }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
{{- end }}

{{- define "ragmux.image" -}}
{{- printf "%s:%s" .Values.image.repository (.Values.image.tag | default (printf "%s-app" .Chart.AppVersion)) }}
{{- end }}

{{- define "ragmux.existingSecret" -}}
{{- required "existingSecret is required: set it to the name of a Secret in the release namespace that holds DATABASE_URL and SECRET_KEY, for example --set existingSecret=ragmux" .Values.existingSecret }}
{{- end }}

{{/* The chart's own variables must not be redefined, least of all with a plain-text value. */}}
{{- define "ragmux.checkExtraEnv" -}}
{{- $reserved := list "DATABASE_URL" "SECRET_KEY" "PORT" }}
{{- if .Values.secretKeys.adminPassword }}
{{- $reserved = append $reserved "ADMIN_PASSWORD" }}
{{- end }}
{{- /* SECRET_KEY is always set from the Secret, so a remote key source cannot start, and a *_FILE variable would be ignored next to it. */}}
{{- $unsupported := list "SECRET_KEY_SOURCE" "SECRET_KEY_FILE" "DATABASE_URL_FILE" }}
{{- range .Values.extraEnv }}
{{- if has .name $unsupported }}
{{- fail (printf "extraEnv must not set %s: the beta chart reads DATABASE_URL and SECRET_KEY from existingSecret only; *_FILE variables and Vault or AWS KMS key sources are not supported" .name) }}
{{- end }}
{{- if has .name $reserved }}
{{- fail (printf "extraEnv must not set %s: the chart sets it (credentials come from existingSecret, the port from service.port)" .name) }}
{{- end }}
{{- end }}
{{- end }}
