package console

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"text/template"
	"time"

	secretbroker "github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/secretbroker"
	sessionstore "github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/session"
	"go.uber.org/zap"
	corev1 "k8s.io/api/core/v1"
)

// ProxiedBase contains common helpers for consoles that proxy to an existing
// service instead of spawning Kubernetes pods.
type ProxiedBase struct {
	Logger       *zap.Logger
	SessionStore sessionstore.Store
	SessionTTL   time.Duration
	Namespace    string
	NameTemplate *template.Template
	SecretBroker *secretbroker.Broker
	GetSecretFn  func(namespace, name string) (*corev1.Secret, error)
}

// StoreSession serializes and stores a session payload.
func (b *ProxiedBase) StoreSession(ctx context.Context, prefix, token string, payload any, ttl time.Duration) error {
	data, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	return b.SessionStore.Set(ctx, SessionKey(prefix, token), data, ttl)
}

// GetSession deserializes a stored session payload.
func (b *ProxiedBase) GetSession(prefix, token string, dest any) bool {
	key := SessionKey(prefix, token)
	payload, err := b.SessionStore.Get(context.Background(), key)
	if errors.Is(err, sessionstore.ErrNotFound) {
		return false
	}
	if err != nil {
		b.warn("failed to read proxied console session", zap.Error(err))
		return false
	}

	var expiry proxiedSessionExpiry
	if err := json.Unmarshal(payload, &expiry); err != nil {
		b.warn("failed to decode proxied console session", zap.Error(err))
		_ = b.SessionStore.Delete(context.Background(), key)
		return false
	}
	if time.Now().After(expiry.ExpiresAt) {
		_ = b.SessionStore.Delete(context.Background(), key)
		return false
	}
	if err := json.Unmarshal(payload, dest); err != nil {
		b.warn("failed to decode proxied console session", zap.Error(err))
		_ = b.SessionStore.Delete(context.Background(), key)
		return false
	}
	return true
}

// TouchSession mutates and re-stores a session payload, extending its TTL.
func (b *ProxiedBase) TouchSession(prefix, token string, mutate func([]byte) []byte) {
	key := SessionKey(prefix, token)
	payload, err := b.SessionStore.Get(context.Background(), key)
	if err != nil {
		return
	}
	next := mutate(payload)
	if len(next) == 0 {
		return
	}
	var expiry proxiedSessionExpiry
	if err := json.Unmarshal(next, &expiry); err != nil || time.Now().After(expiry.ExpiresAt) {
		_ = b.SessionStore.Delete(context.Background(), key)
		return
	}
	if err := b.SessionStore.Set(context.Background(), key, next, time.Until(expiry.ExpiresAt)); err != nil {
		b.warn("failed to refresh proxied console session", zap.Error(err))
	}
}

// ActiveSessionCount returns the number of non-expired sessions for a prefix.
func (b *ProxiedBase) ActiveSessionCount(prefix string) int {
	now := time.Now()
	active := 0
	sessions, err := b.SessionStore.List(context.Background(), prefix)
	if err != nil {
		b.warn("failed to list proxied console sessions", zap.Error(err))
		return 0
	}
	for key, payload := range sessions {
		var expiry proxiedSessionExpiry
		if err := json.Unmarshal(payload, &expiry); err != nil || now.After(expiry.ExpiresAt) {
			_ = b.SessionStore.Delete(context.Background(), key)
			continue
		}
		active++
	}
	return active
}

// ResolveSecretName returns either a configured static secret name or a rendered template result.
func (b *ProxiedBase) ResolveSecretName(staticName, envName, svcNamespace string) (string, error) {
	if strings.TrimSpace(staticName) != "" {
		return strings.TrimSpace(staticName), nil
	}
	if b.NameTemplate == nil {
		return "", fmt.Errorf("secret name is not configured")
	}

	var rendered strings.Builder
	if err := b.NameTemplate.Execute(&rendered, map[string]any{
		"Environment": envName,
		"Namespace":   svcNamespace,
		"Env":         envName,
	}); err != nil {
		return "", fmt.Errorf("render secret name template: %w", err)
	}

	name := strings.TrimSpace(rendered.String())
	if name == "" {
		return "", fmt.Errorf("secret name is not configured")
	}
	return name, nil
}

func (b *ProxiedBase) warn(msg string, fields ...zap.Field) {
	if b.Logger != nil {
		b.Logger.Warn(msg, fields...)
	}
}

type proxiedSessionExpiry struct {
	ExpiresAt time.Time `json:"expiresAt"`
}
