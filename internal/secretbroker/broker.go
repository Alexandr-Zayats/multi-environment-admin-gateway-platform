package secretbroker

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"go.uber.org/zap"
)

type Tool string

const (
	ToolMySQL      Tool = "mysql"
	ToolMongoDB    Tool = "mongodb"
	ToolRabbitMQ   Tool = "rabbitmq"
	ToolRedis      Tool = "redis"
	ToolPostgreSQL Tool = "postgresql"
)

var (
	ErrProviderNotFound = errors.New("secret provider not found")
	ErrSecretNotFound   = errors.New("secret not found")
	ErrMissingKey       = errors.New("secret key not found")
)

type SecretRef struct {
	Provider    string
	Namespace   string
	Name        string
	Environment string
	Tool        Tool
}

type Secret struct {
	Ref       SecretRef
	Data      map[string]string
	FetchedAt time.Time
}

type Provider interface {
	Name() string
	GetSecret(ctx context.Context, ref SecretRef) (Secret, error)
}

type CredentialsRequest struct {
	Provider        string
	Tool            Tool
	Environment     string
	Namespace       string
	Name            string
	UsernameKey     string
	PasswordKey     string
	DatabaseKey     string
	DefaultUsername string
}

type Credentials struct {
	Username string
	Password string
	Database string
}

type Broker struct {
	mu        sync.RWMutex
	providers map[string]Provider
	cache     map[string]cacheEntry
	cacheTTL  time.Duration
	logger    *zap.Logger
	now       func() time.Time
}

type cacheEntry struct {
	secret    Secret
	expiresAt time.Time
}

type Options struct {
	Providers []Provider
	CacheTTL  time.Duration
	Logger    *zap.Logger
}

func New(opts Options) *Broker {
	cacheTTL := opts.CacheTTL
	if cacheTTL < 0 {
		cacheTTL = 0
	}

	logger := opts.Logger
	if logger == nil {
		logger = zap.NewNop()
	}

	b := &Broker{
		providers: map[string]Provider{},
		cache:     map[string]cacheEntry{},
		cacheTTL:  cacheTTL,
		logger:    logger.Named("secret-broker"),
		now:       time.Now,
	}
	for _, provider := range opts.Providers {
		b.Register(provider)
	}
	return b
}

func (b *Broker) Register(provider Provider) {
	if b == nil || provider == nil {
		return
	}
	name := normalizeProvider(provider.Name())
	if name == "" {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.providers[name] = provider
}

func (b *Broker) GetSecret(ctx context.Context, ref SecretRef) (Secret, error) {
	if b == nil {
		return Secret{}, ErrProviderNotFound
	}
	ref.Provider = normalizeProvider(ref.Provider)
	if ref.Provider == "" {
		ref.Provider = KubernetesProviderName
	}

	cacheKey := ref.cacheKey()
	if cacheKey == "" {
		return Secret{}, fmt.Errorf("secret namespace and name are required")
	}

	if cached, ok := b.getCached(cacheKey); ok {
		b.audit("cache_hit", ref, nil, cached.Data)
		return cached, nil
	}

	provider := b.provider(ref.Provider)
	if provider == nil {
		err := fmt.Errorf("%w: %s", ErrProviderNotFound, ref.Provider)
		b.audit("provider_missing", ref, err, nil)
		return Secret{}, err
	}

	secret, err := provider.GetSecret(ctx, ref)
	if err != nil {
		b.audit("fetch_failed", ref, err, nil)
		return Secret{}, err
	}
	secret.Ref = ref
	secret.FetchedAt = b.now().UTC()
	secret.Data = copyMap(secret.Data)

	b.setCached(cacheKey, secret)
	b.audit("fetch_success", ref, nil, secret.Data)
	return secret, nil
}

func (b *Broker) GetCredentials(ctx context.Context, req CredentialsRequest) (Credentials, error) {
	secret, err := b.GetSecret(ctx, SecretRef{
		Provider:    req.Provider,
		Namespace:   req.Namespace,
		Name:        req.Name,
		Environment: req.Environment,
		Tool:        req.Tool,
	})
	if err != nil {
		return Credentials{}, err
	}

	username, ok := secret.Data[req.UsernameKey]
	if !ok || strings.TrimSpace(username) == "" {
		username = strings.TrimSpace(req.DefaultUsername)
		if username == "" {
			return Credentials{}, fmt.Errorf("%w: %s", ErrMissingKey, req.UsernameKey)
		}
	}
	password, ok := secret.Data[req.PasswordKey]
	if !ok || strings.TrimSpace(password) == "" {
		return Credentials{}, fmt.Errorf("%w: %s", ErrMissingKey, req.PasswordKey)
	}

	credentials := Credentials{
		Username: strings.TrimSpace(username),
		Password: strings.TrimSpace(password),
	}
	if req.DatabaseKey != "" {
		if database, ok := secret.Data[req.DatabaseKey]; ok {
			credentials.Database = strings.TrimSpace(database)
		}
	}
	return credentials, nil
}

func (b *Broker) Invalidate(ref SecretRef) {
	if b == nil {
		return
	}
	ref.Provider = normalizeProvider(ref.Provider)
	if ref.Provider == "" {
		ref.Provider = KubernetesProviderName
	}
	key := ref.cacheKey()
	if key == "" {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.cache, key)
}

func (b *Broker) ProviderNames() []string {
	if b == nil {
		return nil
	}
	b.mu.RLock()
	defer b.mu.RUnlock()
	names := make([]string, 0, len(b.providers))
	for name := range b.providers {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func (b *Broker) getCached(key string) (Secret, bool) {
	if b.cacheTTL == 0 {
		return Secret{}, false
	}
	now := b.now().UTC()
	b.mu.Lock()
	defer b.mu.Unlock()
	entry, ok := b.cache[key]
	if !ok {
		return Secret{}, false
	}
	if now.After(entry.expiresAt) {
		delete(b.cache, key)
		return Secret{}, false
	}
	entry.secret.Data = copyMap(entry.secret.Data)
	return entry.secret, true
}

func (b *Broker) setCached(key string, secret Secret) {
	if b.cacheTTL == 0 {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.cache[key] = cacheEntry{
		secret:    secret,
		expiresAt: b.now().UTC().Add(b.cacheTTL),
	}
}

func (b *Broker) provider(name string) Provider {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.providers[normalizeProvider(name)]
}

func (b *Broker) audit(event string, ref SecretRef, err error, data map[string]string) {
	fields := []zap.Field{
		zap.String("event", event),
		zap.String("provider", normalizeProvider(ref.Provider)),
		zap.String("namespace", ref.Namespace),
		zap.String("secret", ref.Name),
		zap.String("environment", ref.Environment),
		zap.String("tool", string(ref.Tool)),
		zap.Strings("keys", sortedKeys(data)),
	}
	if err != nil {
		fields = append(fields, zap.Error(err))
		b.logger.Warn("secret access failed", fields...)
		return
	}
	b.logger.Info("secret access", fields...)
}

func (r SecretRef) cacheKey() string {
	provider := normalizeProvider(r.Provider)
	if provider == "" {
		provider = KubernetesProviderName
	}
	namespace := strings.TrimSpace(r.Namespace)
	name := strings.TrimSpace(r.Name)
	if namespace == "" || name == "" {
		return ""
	}
	return provider + ":" + namespace + "/" + name
}

func normalizeProvider(value string) string {
	return strings.ToLower(strings.TrimSpace(value))
}

func copyMap(in map[string]string) map[string]string {
	out := make(map[string]string, len(in))
	for key, value := range in {
		out[key] = value
	}
	return out
}

func sortedKeys(in map[string]string) []string {
	if len(in) == 0 {
		return nil
	}
	keys := make([]string, 0, len(in))
	for key := range in {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}
