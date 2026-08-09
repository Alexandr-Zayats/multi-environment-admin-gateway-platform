package config

import (
	"fmt"
	"strings"

	"github.com/spf13/viper"
)

type ServerConfig struct {
	Host         string `mapstructure:"host"`
	Port         int    `mapstructure:"port"`
	ReadTimeout  string `mapstructure:"read_timeout"`
	WriteTimeout string `mapstructure:"write_timeout"`
	IdleTimeout  string `mapstructure:"idle_timeout"`
}

type AppConfig struct {
	Name        string `mapstructure:"name"`
	Environment string `mapstructure:"environment"`
}

type LogConfig struct {
	Level string `mapstructure:"level"`
}

type Config struct {
	Server     ServerConfig            `mapstructure:"server"`
	App        AppConfig               `mapstructure:"app"`
	Logging    LogConfig               `mapstructure:"logging"`
	Instance   string                  `mapstructure:"instance"`
	Kubernetes KubernetesConfig        `mapstructure:"kubernetes"`
	Auth       AuthConfig              `mapstructure:"auth"`
	RBAC       RBACConfig              `mapstructure:"rbac"`
	Proxy      ProxyConfig             `mapstructure:"proxy"`
	MySQL      MySQLConsoleConfig      `mapstructure:"mysql_console"`
	Mongo      MongoConsoleConfig      `mapstructure:"mongo_console"`
	RabbitMQ   RabbitMQConsoleConfig   `mapstructure:"rabbitmq_console"`
	Redis      RedisConsoleConfig      `mapstructure:"redis_console"`
	PostgreSQL PostgreSQLConsoleConfig `mapstructure:"postgresql_console"`
	Memcached  MemcachedConsoleConfig  `mapstructure:"memcached_console"`
	Security   SecurityConfig          `mapstructure:"security"`
	Session    SessionConfig           `mapstructure:"session"`
	Secrets    SecretBrokerConfig      `mapstructure:"secrets"`
	Audit      AuditConfig             `mapstructure:"audit"`
	Discovery  DiscoveryConfig         `mapstructure:"discovery"`
}

type DiscoveryConfig struct {
	Grouping GroupingConfig `mapstructure:"grouping"`
}

type GroupingConfig struct {
	Enabled   bool   `mapstructure:"enabled"`
	Separator string `mapstructure:"separator"`
}

type KubernetesConfig struct {
	Enabled                    bool   `mapstructure:"enabled"`
	RetryMax                   int    `mapstructure:"retry_max"`
	RetryDelay                 string `mapstructure:"retry_delay"`
	ConnectTimeout             string `mapstructure:"connect_timeout"`
	MasterURL                  string `mapstructure:"master_url"`
	KubeconfigPath             string `mapstructure:"kubeconfig"`
	InformerWatchdogEnabled    bool   `mapstructure:"informer_watchdog_enabled"`
	InformerWatchdogInterval   string `mapstructure:"informer_watchdog_interval"`
	InformerWatchdogStaleAfter string `mapstructure:"informer_watchdog_stale_after"`
}

type AuthConfig struct {
	Enabled         bool                          `mapstructure:"enabled"`
	DefaultProvider string                        `mapstructure:"default_provider"`
	IssuerURL       string                        `mapstructure:"issuer_url"`
	ClientID        string                        `mapstructure:"client_id"`
	ClientSecret    string                        `mapstructure:"client_secret"`
	RedirectURL     string                        `mapstructure:"redirect_url"`
	Providers       map[string]OIDCProviderConfig `mapstructure:"providers"`
	ProvidersJSON   string                        `mapstructure:"providers_json"`
	CookieSecret    string                        `mapstructure:"cookie_secret"`
	CSRFSecret      string                        `mapstructure:"csrf_secret"`
	SessionTTL      string                        `mapstructure:"session_ttl"`
	AllowedDomains  []string                      `mapstructure:"allowed_domains"`
	CookieSecure    bool                          `mapstructure:"cookie_secure"`
	SuccessRedirect string                        `mapstructure:"success_redirect"`
	LogoutRedirect  string                        `mapstructure:"logout_redirect"`
}

type OIDCProviderConfig struct {
	Name         string `mapstructure:"name"`
	Type         string `mapstructure:"type"`
	IssuerURL    string `mapstructure:"issuer_url"`
	ClientID     string `mapstructure:"client_id"`
	ClientSecret string `mapstructure:"client_secret"`
	RedirectURL  string `mapstructure:"redirect_url"`
}

type RBACConfig struct {
	Enabled     bool       `mapstructure:"enabled"`
	DefaultRole string     `mapstructure:"default_role"`
	Users       []RBACUser `mapstructure:"users"`
}

type RBACUser struct {
	Email string   `mapstructure:"email"`
	Role  string   `mapstructure:"role"`
	Teams []string `mapstructure:"teams"`
}

type ProxyConfig struct {
	Enabled                bool   `mapstructure:"enabled"`
	BasePath               string `mapstructure:"base_path"`
	AdminRouteMode         string `mapstructure:"admin_route_mode"`
	AdminRouteHost         string `mapstructure:"admin_route_host"`
	AdminToolsCookieDomain string `mapstructure:"admin_tools_cookie_domain"`
	RequestTimeout         string `mapstructure:"request_timeout"`
	DialTimeout            string `mapstructure:"dial_timeout"`
	ResponseHeaderTimeout  string `mapstructure:"response_header_timeout"`
	IdleConnTimeout        string `mapstructure:"idle_conn_timeout"`
	KeepAlive              string `mapstructure:"keep_alive"`
	MaxIdleConns           int    `mapstructure:"max_idle_conns"`
	MaxConnsPerHost        int    `mapstructure:"max_conns_per_host"`
	RouteCacheTTL          string `mapstructure:"route_cache_ttl"`
}

type SecurityConfig struct {
	Enabled              bool            `mapstructure:"enabled"`
	TrustedOrigins       []string        `mapstructure:"trusted_origins"`
	RequireOrigin        bool            `mapstructure:"require_origin"`
	BypassNoOrigin       bool            `mapstructure:"bypass_no_origin"`
	MaxHeaderNameLength  int             `mapstructure:"max_header_name_length"`
	MaxHeaderValueLength int             `mapstructure:"max_header_value_length"`
	CSP                  string          `mapstructure:"csp"`
	FrameOptions         string          `mapstructure:"frame_options"`
	ReferrerPolicy       string          `mapstructure:"referrer_policy"`
	PermissionsPolicy    string          `mapstructure:"permissions_policy"`
	ContentTypeNoSniff   bool            `mapstructure:"content_type_nosniff"`
	HSTSSeconds          int             `mapstructure:"hsts_seconds"`
	RateLimit            RateLimitConfig `mapstructure:"rate_limit"`
}

type RateLimitConfig struct {
	Enabled           bool `mapstructure:"enabled"`
	RequestsPerMinute int  `mapstructure:"requests_per_minute"`
	Burst             int  `mapstructure:"burst"`
}

type SessionConfig struct {
	Backend   string             `mapstructure:"backend"`
	KeyPrefix string             `mapstructure:"key_prefix"`
	Redis     RedisSessionConfig `mapstructure:"redis"`
}

type RedisSessionConfig struct {
	Address  string `mapstructure:"address"`
	Username string `mapstructure:"username"`
	Password string `mapstructure:"password"`
	DB       int    `mapstructure:"db"`
	TLS      bool   `mapstructure:"tls"`
}

type SecretBrokerConfig struct {
	CacheTTL string `mapstructure:"cache_ttl"`
}

type AuditConfig struct {
	Enabled      bool              `mapstructure:"enabled"`
	BufferSize   int               `mapstructure:"buffer_size"`
	HTTPEndpoint string            `mapstructure:"http_endpoint"`
	HTTPTimeout  string            `mapstructure:"http_timeout"`
	HTTPHeaders  map[string]string `mapstructure:"http_headers"`
}

type MySQLConsoleConfig struct {
	Enabled             bool   `mapstructure:"enabled"`
	Image               string `mapstructure:"image"`
	ImagePullPolicy     string `mapstructure:"image_pull_policy"`
	GatewayHost         string `mapstructure:"gateway_host"`
	PodNamespace        string `mapstructure:"pod_namespace"`
	IdleTimeout         string `mapstructure:"idle_timeout"`
	CleanupInterval     string `mapstructure:"cleanup_interval"`
	ReadinessTimeout    string `mapstructure:"readiness_timeout"`
	MySQLPort           int32  `mapstructure:"mysql_port"`
	PhpMyAdminService   string `mapstructure:"phpmyadmin_service"`
	PhpMyAdminNamespace string `mapstructure:"phpmyadmin_namespace"`
	SecretNamespace     string `mapstructure:"secret_namespace"`
	PhpMyAdminPort      int32  `mapstructure:"phpmyadmin_port"`
	SecretName          string `mapstructure:"secret_name"`
	SecretNameTemplate  string `mapstructure:"secret_name_template"`
	SecretUserKey       string `mapstructure:"secret_user_key"`
	SecretPasswordKey   string `mapstructure:"secret_password_key"`
	DefaultUsername     string `mapstructure:"default_username"`
	SessionTTL          string `mapstructure:"session_ttl"`
}

type MongoConsoleConfig struct {
	Enabled            bool   `mapstructure:"enabled"`
	PodNamespace       string `mapstructure:"pod_namespace"`
	SecretNamespace    string `mapstructure:"secret_namespace"`
	Image              string `mapstructure:"image"`
	ImagePullPolicy    string `mapstructure:"image_pull_policy"`
	MongoPort          int32  `mapstructure:"mongo_port"`
	MongoDatabase      string `mapstructure:"mongo_database"`
	SecretName         string `mapstructure:"secret_name"`
	SecretNameTemplate string `mapstructure:"secret_name_template"`
	SecretUserKey      string `mapstructure:"secret_user_key"`
	SecretPasswordKey  string `mapstructure:"secret_password_key"`
	SecretDatabaseKey  string `mapstructure:"secret_database_key"`
	DefaultUsername    string `mapstructure:"default_username"`
	SessionTTL         string `mapstructure:"session_ttl"`
	IdleTimeout        string `mapstructure:"idle_timeout"`
	CleanupInterval    string `mapstructure:"cleanup_interval"`
	ReadinessTimeout   string `mapstructure:"readiness_timeout"`
}

type RabbitMQConsoleConfig struct {
	Enabled            bool   `mapstructure:"enabled"`
	SecretName         string `mapstructure:"secret_name"`
	SecretNameTemplate string `mapstructure:"secret_name_template"`
	SecretNamespace    string `mapstructure:"secret_namespace"`
	SecretUserKey      string `mapstructure:"secret_user_key"`
	SecretPasswordKey  string `mapstructure:"secret_password_key"`
	DefaultUsername    string `mapstructure:"default_username"`
	SessionTTL         string `mapstructure:"session_ttl"`
}

type RedisConsoleConfig struct {
	Enabled            bool   `mapstructure:"enabled"`
	PodNamespace       string `mapstructure:"pod_namespace"`
	SecretNamespace    string `mapstructure:"secret_namespace"`
	Image              string `mapstructure:"image"`
	ImagePullPolicy    string `mapstructure:"image_pull_policy"`
	RedisPort          int32  `mapstructure:"redis_port"`
	SecretName         string `mapstructure:"secret_name"`
	SecretNameTemplate string `mapstructure:"secret_name_template"`
	SecretPasswordKey  string `mapstructure:"secret_password_key"`
	SecretUsernameKey  string `mapstructure:"secret_username_key"`
	SessionTTL         string `mapstructure:"session_ttl"`
	IdleTimeout        string `mapstructure:"idle_timeout"`
	CleanupInterval    string `mapstructure:"cleanup_interval"`
	ReadinessTimeout   string `mapstructure:"readiness_timeout"`
}

type PostgreSQLConsoleConfig struct {
	Enabled            bool   `mapstructure:"enabled"`
	PodNamespace       string `mapstructure:"pod_namespace"`
	SecretNamespace    string `mapstructure:"secret_namespace"`
	Image              string `mapstructure:"image"`
	ImagePullPolicy    string `mapstructure:"image_pull_policy"`
	PgPort             int32  `mapstructure:"pg_port"`
	DefaultDatabase    string `mapstructure:"default_database"`
	SecretName         string `mapstructure:"secret_name"`
	SecretNameTemplate string `mapstructure:"secret_name_template"`
	SecretUserKey      string `mapstructure:"secret_user_key"`
	SecretPasswordKey  string `mapstructure:"secret_password_key"`
	SecretDatabaseKey  string `mapstructure:"secret_database_key"`
	DefaultUsername    string `mapstructure:"default_username"`
	SessionTTL         string `mapstructure:"session_ttl"`
	IdleTimeout        string `mapstructure:"idle_timeout"`
	CleanupInterval    string `mapstructure:"cleanup_interval"`
	ReadinessTimeout   string `mapstructure:"readiness_timeout"`
}

type MemcachedConsoleConfig struct {
	Enabled        bool   `mapstructure:"enabled"`
	MemcachedPort  int32  `mapstructure:"memcached_port"`
	ConnectTimeout string `mapstructure:"connect_timeout"`
	ReadTimeout    string `mapstructure:"read_timeout"`
}

func (c *Config) Addr() string {
	return fmt.Sprintf("%s:%d", c.Server.Host, c.Server.Port)
}

func Load() (*Config, error) {
	viper.SetConfigName("config")
	viper.SetConfigType("yaml")
	viper.AddConfigPath("./configs")
	viper.AddConfigPath("/etc/gateway")
	viper.AddConfigPath(".")

	viper.SetDefault("server.host", "0.0.0.0")
	viper.SetDefault("server.port", 8080)
	viper.SetDefault("server.read_timeout", "5s")
	viper.SetDefault("server.write_timeout", "10s")
	viper.SetDefault("server.idle_timeout", "120s")
	viper.SetDefault("app.name", "admin-gateway")
	viper.SetDefault("app.environment", "development")
	viper.SetDefault("logging.level", "info")
	viper.SetDefault("instance", "local")
	viper.SetDefault("kubernetes.enabled", true)
	viper.SetDefault("kubernetes.retry_max", 5)
	viper.SetDefault("kubernetes.retry_delay", "1s")
	viper.SetDefault("kubernetes.connect_timeout", "5s")
	viper.SetDefault("kubernetes.informer_watchdog_enabled", true)
	viper.SetDefault("kubernetes.informer_watchdog_interval", "1m")
	viper.SetDefault("kubernetes.informer_watchdog_stale_after", "2m")
	viper.SetDefault("auth.enabled", false)
	viper.SetDefault("auth.default_provider", "")
	viper.SetDefault("auth.issuer_url", "https://accounts.google.com")
	viper.SetDefault("auth.client_id", "")
	viper.SetDefault("auth.client_secret", "")
	viper.SetDefault("auth.cookie_secret", "")
	viper.SetDefault("auth.csrf_secret", "")
	viper.SetDefault("auth.providers", map[string]any{})
	viper.SetDefault("auth.providers_json", "")
	viper.SetDefault("auth.session_ttl", "24h")
	viper.SetDefault("auth.allowed_domains", []string{"example.org", "example.com", "example.net"})
	viper.SetDefault("auth.cookie_secure", false)
	viper.SetDefault("auth.success_redirect", "/")
	viper.SetDefault("auth.logout_redirect", "/")
	viper.SetDefault("auth.redirect_url", "http://localhost:8080/api/auth/callback")
	viper.SetDefault("rbac.enabled", false)
	viper.SetDefault("rbac.default_role", "")
	viper.SetDefault("rbac.users", []map[string]any{})
	viper.SetDefault("proxy.enabled", true)
	viper.SetDefault("proxy.base_path", "/api/proxy")
	viper.SetDefault("proxy.admin_route_mode", "path-prefix")
	viper.SetDefault("proxy.admin_route_host", "admin.tools.example.com")
	viper.SetDefault("proxy.admin_tools_cookie_domain", "admin.tools.example.com")
	viper.SetDefault("proxy.request_timeout", "30s")
	viper.SetDefault("proxy.dial_timeout", "5s")
	viper.SetDefault("proxy.response_header_timeout", "10s")
	viper.SetDefault("proxy.idle_conn_timeout", "90s")
	viper.SetDefault("proxy.keep_alive", "30s")
	viper.SetDefault("proxy.max_idle_conns", 100)
	viper.SetDefault("proxy.max_conns_per_host", 20)
	viper.SetDefault("proxy.route_cache_ttl", "5s")
	viper.SetDefault("security.enabled", true)
	viper.SetDefault("security.trusted_origins", []string{})
	viper.SetDefault("security.require_origin", true)
	viper.SetDefault("security.bypass_no_origin", false)
	viper.SetDefault("security.max_header_name_length", 128)
	viper.SetDefault("security.max_header_value_length", 8192)
	viper.SetDefault("security.hsts_seconds", 31536000)
	viper.SetDefault("security.csp", "default-src 'self'; base-uri 'self'; frame-ancestors 'none'; object-src 'none'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; connect-src 'self'")
	viper.SetDefault("security.frame_options", "DENY")
	viper.SetDefault("security.referrer_policy", "no-referrer")
	viper.SetDefault("security.permissions_policy", "accelerometer=(),autoplay=(),camera=(),geolocation=(),gyroscope=(),magnetometer=(),microphone=(),payment=(),usb=()")
	viper.SetDefault("security.content_type_nosniff", true)
	viper.SetDefault("security.rate_limit.enabled", true)
	viper.SetDefault("security.rate_limit.requests_per_minute", 300)
	viper.SetDefault("security.rate_limit.burst", 120)
	viper.SetDefault("session.backend", "memory")
	viper.SetDefault("session.key_prefix", "admin-gateway")
	viper.SetDefault("session.redis.address", "redis:6379")
	viper.SetDefault("session.redis.username", "")
	viper.SetDefault("session.redis.password", "")
	viper.SetDefault("session.redis.db", 0)
	viper.SetDefault("session.redis.tls", false)
	viper.SetDefault("secrets.cache_ttl", "5m")
	viper.SetDefault("audit.enabled", true)
	viper.SetDefault("audit.buffer_size", 1024)
	viper.SetDefault("audit.http_endpoint", "")
	viper.SetDefault("audit.http_timeout", "3s")
	viper.SetDefault("audit.http_headers", map[string]string{})
	viper.SetDefault("mysql_console.enabled", false)
	viper.SetDefault("mysql_console.phpmyadmin_service", "")
	viper.SetDefault("mysql_console.phpmyadmin_namespace", "")
	viper.SetDefault("mysql_console.pod_namespace", "")
	viper.SetDefault("mysql_console.phpmyadmin_port", 80)
	viper.SetDefault("mysql_console.image", "")
	viper.SetDefault("mysql_console.image_pull_policy", "IfNotPresent")
	viper.SetDefault("mysql_console.gateway_host", "")
	viper.SetDefault("mysql_console.mysql_port", 3306)
	viper.SetDefault("mysql_console.secret_name", "")
	viper.SetDefault("mysql_console.secret_name_template", "")
	viper.SetDefault("mysql_console.secret_user_key", "username")
	viper.SetDefault("mysql_console.secret_password_key", "password")
	viper.SetDefault("mysql_console.default_username", "")
	viper.SetDefault("mysql_console.session_ttl", "10m")
	viper.SetDefault("mysql_console.idle_timeout", "15m")
	viper.SetDefault("mysql_console.cleanup_interval", "30s")
	viper.SetDefault("mysql_console.readiness_timeout", "60s")
	viper.SetDefault("mongo_console.enabled", false)
	viper.SetDefault("mongo_console.pod_namespace", "")
	viper.SetDefault("mongo_console.image", "mongo-express:1.0.2-20")
	viper.SetDefault("mongo_console.image_pull_policy", "IfNotPresent")
	viper.SetDefault("mongo_console.mongo_port", 27017)
	viper.SetDefault("mongo_console.mongo_database", "admin")
	viper.SetDefault("mongo_console.secret_name", "")
	viper.SetDefault("mongo_console.secret_name_template", "")
	viper.SetDefault("mongo_console.secret_user_key", "username")
	viper.SetDefault("mongo_console.secret_password_key", "password")
	viper.SetDefault("mongo_console.secret_database_key", "")
	viper.SetDefault("mongo_console.default_username", "")
	viper.SetDefault("mongo_console.session_ttl", "10m")
	viper.SetDefault("mongo_console.idle_timeout", "15m")
	viper.SetDefault("mongo_console.cleanup_interval", "30s")
	viper.SetDefault("mongo_console.readiness_timeout", "60s")
	viper.SetDefault("rabbitmq_console.enabled", false)
	viper.SetDefault("rabbitmq_console.secret_name", "")
	viper.SetDefault("rabbitmq_console.secret_name_template", "")
	viper.SetDefault("rabbitmq_console.secret_namespace", "")
	viper.SetDefault("rabbitmq_console.secret_user_key", "username")
	viper.SetDefault("rabbitmq_console.secret_password_key", "rabbitmq-password")
	viper.SetDefault("rabbitmq_console.default_username", "user")
	viper.SetDefault("rabbitmq_console.session_ttl", "10m")
	viper.SetDefault("redis_console.enabled", false)
	viper.SetDefault("redis_console.pod_namespace", "")
	viper.SetDefault("redis_console.image", "ghcr.io/joeferner/redis-commander:0.9.1")
	viper.SetDefault("redis_console.image_pull_policy", "IfNotPresent")
	viper.SetDefault("redis_console.redis_port", 6379)
	viper.SetDefault("redis_console.secret_name", "redis")
	viper.SetDefault("redis_console.secret_name_template", "")
	viper.SetDefault("redis_console.secret_password_key", "redis-password")
	viper.SetDefault("redis_console.secret_username_key", "username")
	viper.SetDefault("redis_console.session_ttl", "10m")
	viper.SetDefault("redis_console.idle_timeout", "15m")
	viper.SetDefault("redis_console.cleanup_interval", "30s")
	viper.SetDefault("redis_console.readiness_timeout", "60s")
	viper.SetDefault("postgresql_console.enabled", false)
	viper.SetDefault("postgresql_console.pod_namespace", "")
	viper.SetDefault("postgresql_console.image", "sosedoff/pgweb:latest")
	viper.SetDefault("postgresql_console.image_pull_policy", "IfNotPresent")
	viper.SetDefault("postgresql_console.pg_port", 5432)
	viper.SetDefault("postgresql_console.default_database", "postgres")
	viper.SetDefault("postgresql_console.secret_name", "postgresql")
	viper.SetDefault("postgresql_console.secret_name_template", "")
	viper.SetDefault("postgresql_console.secret_user_key", "username")
	viper.SetDefault("postgresql_console.secret_password_key", "password")
	viper.SetDefault("postgresql_console.secret_database_key", "database")
	viper.SetDefault("postgresql_console.default_username", "")
	viper.SetDefault("postgresql_console.session_ttl", "10m")
	viper.SetDefault("postgresql_console.idle_timeout", "15m")
	viper.SetDefault("postgresql_console.cleanup_interval", "30s")
	viper.SetDefault("postgresql_console.readiness_timeout", "60s")
	viper.SetDefault("memcached_console.enabled", false)
	viper.SetDefault("memcached_console.memcached_port", 11211)
	viper.SetDefault("memcached_console.connect_timeout", "3s")
	viper.SetDefault("memcached_console.read_timeout", "5s")
	viper.SetDefault("discovery.grouping.enabled", false)
	viper.SetDefault("discovery.grouping.separator", "-")

	viper.SetEnvPrefix("GATEWAY")
	viper.SetEnvKeyReplacer(strings.NewReplacer(".", "_"))
	viper.AutomaticEnv()

	if err := viper.ReadInConfig(); err != nil {
		if _, ok := err.(viper.ConfigFileNotFoundError); !ok {
			return nil, err
		}
	}

	cfg := &Config{}
	if err := viper.Unmarshal(cfg); err != nil {
		return nil, err
	}
	return cfg, nil
}
