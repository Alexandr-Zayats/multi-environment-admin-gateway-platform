{{- define "admin-gateway.name" -}}
{{- .Chart.Name -}}
{{- end -}}

{{- define "admin-gateway.image" -}}
{{- $image := .image -}}
{{- $repository := required "image.repository is required" $image.repository -}}
{{- $tag := default .defaultTag $image.tag -}}
{{- $name := $image.name | default "" -}}
{{- if $name }}
{{- printf "%s/%s:%s" $repository $name $tag | quote }}
{{- else }}
{{- printf "%s:%s" $repository $tag | quote }}
{{- end -}}
{{- end -}}

{{- define "admin-gateway.fullname" -}}
{{- if .Values.fullnameOverride -}}
{{- .Values.fullnameOverride | trunc 63 | trimSuffix "-" -}}
{{- else -}}
{{- printf "%s-%s" .Release.Name .Chart.Name | trunc 63 | trimSuffix "-" -}}
{{- end -}}
{{- end -}}

{{- define "admin-gateway.labels" -}}
helm.sh/chart: {{ .Chart.Name }}-{{ .Chart.Version | replace "+" "_" }}
app.kubernetes.io/name: {{ include "admin-gateway.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end -}}

{{- define "admin-gateway.selectorLabels" -}}
app.kubernetes.io/name: {{ include "admin-gateway.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end -}}

{{- define "admin-gateway.serviceAccountName" -}}
{{- if .Values.serviceAccount.create -}}
{{- default (include "admin-gateway.fullname" .) .Values.serviceAccount.name -}}
{{- else -}}
{{- .Values.serviceAccount.name -}}
{{- end -}}
{{- end -}}

{{- define "admin-gateway.phpmyadmin.name" -}}
{{- if .Values.phpMyAdmin.nameOverride -}}
{{- .Values.phpMyAdmin.nameOverride | trunc 63 | trimSuffix "-" -}}
{{- else -}}
{{- printf "%s-phpmyadmin" (include "admin-gateway.fullname" .) | trunc 63 | trimSuffix "-" -}}
{{- end -}}
{{- end -}}

{{- define "admin-gateway.phpmyadmin.fullname" -}}
{{- if .Values.phpMyAdmin.fullnameOverride -}}
{{- .Values.phpMyAdmin.fullnameOverride | trunc 63 | trimSuffix "-" -}}
{{- else -}}
{{- printf "%s-phpmyadmin" (include "admin-gateway.fullname" .) | trunc 63 | trimSuffix "-" -}}
{{- end -}}
{{- end -}}

{{- define "admin-gateway.phpmyadmin.labels" -}}
helm.sh/chart: {{ .Chart.Name }}-{{ .Chart.Version | replace "+" "_" }}
app.kubernetes.io/name: {{ include "admin-gateway.phpmyadmin.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end -}}

{{- define "admin-gateway.phpmyadmin.selectorLabels" -}}
app.kubernetes.io/name: {{ include "admin-gateway.phpmyadmin.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end -}}

{{- define "admin-gateway.phpmyadmin.serviceAccountName" -}}
{{- if .Values.phpMyAdmin.serviceAccount.create -}}
{{- include "admin-gateway.phpmyadmin.fullname" . }}
{{- else if .Values.phpMyAdmin.serviceAccount.name -}}
{{- .Values.phpMyAdmin.serviceAccount.name -}}
{{- else -}}
default
{{- end -}}
{{- end -}}

{{- define "admin-gateway.mongoexpress.name" -}}
{{- if .Values.mongoExpress.nameOverride -}}
{{- .Values.mongoExpress.nameOverride | trunc 63 | trimSuffix "-" -}}
{{- else -}}
{{- printf "%s-mongo-express" (include "admin-gateway.fullname" .) | trunc 63 | trimSuffix "-" -}}
{{- end -}}
{{- end -}}

{{- define "admin-gateway.mongoexpress.fullname" -}}
{{- if .Values.mongoExpress.fullnameOverride -}}
{{- .Values.mongoExpress.fullnameOverride | trunc 63 | trimSuffix "-" -}}
{{- else -}}
{{- printf "%s-mongo-express" (include "admin-gateway.fullname" .) | trunc 63 | trimSuffix "-" -}}
{{- end -}}
{{- end -}}

{{- define "admin-gateway.refName" -}}
{{- $ref := . -}}
{{- if or (kindIs "map[string]interface {}" $ref) (kindIs "map[interface {}]interface {}" $ref) -}}
{{- if hasKey $ref "name" -}}
{{- $ref = index $ref "name" -}}
{{- end -}}
{{- end -}}
{{- printf "%v" $ref -}}
{{- end -}}

{{- define "admin-gateway.mongoexpress.labels" -}}
helm.sh/chart: {{ .Chart.Name }}-{{ .Chart.Version | replace "+" "_" }}
app.kubernetes.io/name: {{ include "admin-gateway.mongoexpress.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end -}}

{{- define "admin-gateway.mongoexpress.selectorLabels" -}}
app.kubernetes.io/name: {{ include "admin-gateway.mongoexpress.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end -}}

{{- define "admin-gateway.mongoexpress.serviceAccountName" -}}
{{- if .Values.mongoExpress.serviceAccount.create -}}
{{- include "admin-gateway.mongoexpress.fullname" . }}
{{- else if .Values.mongoExpress.serviceAccount.name -}}
{{- .Values.mongoExpress.serviceAccount.name -}}
{{- else -}}
default
{{- end -}}
{{- end -}}

{{- define "admin-gateway.web.name" -}}
{{- if .Values.web.nameOverride -}}
{{- .Values.web.nameOverride | trunc 63 | trimSuffix "-" -}}
{{- else -}}
{{- printf "%s-web" (include "admin-gateway.fullname" .) | trunc 63 | trimSuffix "-" -}}
{{- end -}}
{{- end -}}

{{- define "admin-gateway.web.fullname" -}}
{{- if .Values.web.fullnameOverride -}}
{{- .Values.web.fullnameOverride | trunc 63 | trimSuffix "-" -}}
{{- else -}}
{{- printf "%s-web" (include "admin-gateway.fullname" .) | trunc 63 | trimSuffix "-" -}}
{{- end -}}
{{- end -}}

{{- define "admin-gateway.web.labels" -}}
helm.sh/chart: {{ .Chart.Name }}-{{ .Chart.Version | replace "+" "_" }}
app.kubernetes.io/name: {{ include "admin-gateway.web.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end -}}

{{- define "admin-gateway.web.selectorLabels" -}}
app.kubernetes.io/name: {{ include "admin-gateway.web.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end -}}
