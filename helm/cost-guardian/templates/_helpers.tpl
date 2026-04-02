{{/*
helm/cost-guardian/templates/_helpers.tpl

Named template definitions shared across all chart templates.
Follows the standard Helm chart boilerplate conventions.
*/}}

{{/*
Expand the name of the chart.
*/}}
{{- define "cost-guardian.name" -}}
{{- default .Chart.Name .Values.nameOverride | trunc 63 | trimSuffix "-" }}
{{- end }}

{{/*
Create a default fully qualified app name.
We truncate at 63 chars because some Kubernetes name fields are limited to this.
If the release name already contains the chart name, we don't duplicate it.
*/}}
{{- define "cost-guardian.fullname" -}}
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

{{/*
Create chart name and version as used by the "helm.sh/chart" label.
*/}}
{{- define "cost-guardian.chart" -}}
{{- printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" | trunc 63 | trimSuffix "-" }}
{{- end }}

{{/*
Common labels applied to every resource in this chart.
These are the labels Helm uses for `helm list` and `helm status` tracking.
*/}}
{{- define "cost-guardian.labels" -}}
helm.sh/chart: {{ include "cost-guardian.chart" . }}
{{ include "cost-guardian.selectorLabels" . }}
{{- if .Chart.AppVersion }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
{{- end }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
{{- end }}

{{/*
Selector labels — the minimal set used in matchLabels and service selectors.
These must be immutable after the first deployment (changing them breaks selectors).
*/}}
{{- define "cost-guardian.selectorLabels" -}}
app.kubernetes.io/name: {{ include "cost-guardian.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
app: cost-guardian
{{- end }}

{{/*
The name of the ServiceAccount to use.
If a custom name is provided in values, use that; otherwise use the fullname.
*/}}
{{- define "cost-guardian.serviceAccountName" -}}
{{- if .Values.serviceAccount.create }}
{{- default (include "cost-guardian.fullname" .) .Values.serviceAccount.name }}
{{- else }}
{{- default "default" .Values.serviceAccount.name }}
{{- end }}
{{- end }}

{{/*
Render the operator image reference, combining repository + tag.
Falls back to the chart's appVersion if no tag is set in values.
*/}}
{{- define "cost-guardian.image" -}}
{{- printf "%s:%s" .Values.image.repository (default .Chart.AppVersion .Values.image.tag) }}
{{- end }}
