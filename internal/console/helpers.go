package console

import (
	"net"
	"net/http"
	"strings"

	corev1 "k8s.io/api/core/v1"
)

func SanitizeDNSLabel(value string) string {
	trimmed := strings.ToLower(strings.TrimSpace(strings.ReplaceAll(value, "_", "-")))
	trimmed = strings.Trim(trimmed, "-")
	if len(trimmed) > 63 {
		trimmed = strings.Trim(trimmed[:63], "-")
	}
	if trimmed == "" {
		return "default"
	}
	return trimmed
}

func SetForwardHeaders(req *http.Request, remoteAddr string) {
	clientIP, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		clientIP = remoteAddr
	}
	req.Header.Set("X-Forwarded-Host", req.Host)
	req.Header.Set("X-Forwarded-For", clientIP)
	req.Header.Set("X-Real-IP", clientIP)
	req.Header.Set("X-Forwarded-Server", "admin-gateway")
	if req.TLS != nil {
		req.Header.Set("X-Forwarded-Proto", "https")
	} else {
		req.Header.Set("X-Forwarded-Proto", "http")
	}
}

func ParseImagePullPolicy(value string) corev1.PullPolicy {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "always":
		return corev1.PullAlways
	case "never":
		return corev1.PullNever
	default:
		return corev1.PullIfNotPresent
	}
}

func BoolPtr(v bool) *bool    { return &v }
func Int64Ptr(v int64) *int64 { return &v }

func NonEmptyOrDefault(value, fallback string) string {
	if strings.TrimSpace(value) == "" {
		return fallback
	}
	return value
}

func SecretStringValue(secret *corev1.Secret, key string) (string, bool) {
	if secret == nil || key == "" {
		return "", false
	}
	if v, ok := secret.Data[key]; ok {
		return strings.TrimSpace(string(v)), true
	}
	if v, ok := secret.StringData[key]; ok {
		return strings.TrimSpace(v), true
	}
	return "", false
}
