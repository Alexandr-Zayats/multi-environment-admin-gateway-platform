# Multi-Environment Admin Gateway Platform

[![CI](https://github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/actions/workflows/ci.yml/badge.svg)](https://github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/actions/workflows/ci.yml)
[![Go](https://img.shields.io/github/go-mod/go-version/Alexandr-Zayats/multi-environment-admin-gateway-platform)](go.mod)
[![Kubernetes](https://img.shields.io/badge/Kubernetes-native-326CE5?logo=kubernetes&logoColor=white)](.deploy/helm)
[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](LICENSE)

A Kubernetes-native admin gateway with a Go control plane and a Next.js frontend.  
Provides on-demand web consoles for MySQL, MongoDB, Redis, PostgreSQL, RabbitMQ, and Memcached — all behind a unified OIDC authentication and RBAC layer.

It is designed as a secure self-service layer between engineering teams and environment-specific administrative tooling. Provider credentials, deployment domains and environment-specific secrets are supplied at deployment time.

## Project profile

Reference implementation of a Kubernetes-native platform product: one audited
entry point for privileged operational consoles, with identity and policy
enforced before any environment access is created.

---

## Table of contents

- [Local development](#local-development)
- [Architecture](#architecture)
- [Project layout](#project-layout)
- [Make targets](#make-targets)
- [Full configuration reference](#full-configuration-reference)
  - [server](#server)
  - [app / logging / instance](#app--logging--instance)
  - [kubernetes](#kubernetes)
  - [auth](#auth)
  - [rbac](#rbac)
  - [proxy](#proxy)
  - [security](#security)
  - [session](#session)
  - [secrets](#secrets)
  - [audit](#audit)
  - [discovery](#discovery)
  - [mysql\_console](#mysql_console)
  - [mongo\_console](#mongo_console)
  - [rabbitmq\_console](#rabbitmq_console)
  - [redis\_console](#redis_console)
  - [postgresql\_console](#postgresql_console)
  - [memcached\_console](#memcached_console)
- [Admin consoles overview](#admin-consoles-overview)
- [Service discovery labels](#service-discovery-labels)
- [Generic reverse proxy](#generic-reverse-proxy)
- [Distributed sessions](#distributed-sessions)
- [Secret broker](#secret-broker)
- [Audit platform](#audit-platform)
- [Security hardening](#security-hardening)
- [Frontend authentication integration](#frontend-authentication-integration)
- [Helm chart](#helm-chart)

---

## Architecture

```mermaid
flowchart LR
    User["Engineer"] --> Web["Next.js portal"]
    Web --> API["Go control plane"]
    API --> OIDC["OIDC provider"]
    API --> RBAC["RBAC and policy"]
    API --> Discovery["Kubernetes discovery"]
    Discovery --> Services["Environment services"]
    API --> Sessions["Session backend"]
    API --> Audit["Audit events"]
    API --> Consoles["Ephemeral admin consoles"]
    Consoles --> Services
```

The control plane discovers explicitly labelled services, authorizes every launch and proxy request, brokers short-lived credentials, and records auditable events. The frontend provides one entry point without exposing infrastructure credentials to the browser.

Key design properties:

- OIDC authentication and configurable role-based authorization.
- Kubernetes-native service discovery and Helm deployment.
- Short-lived launch sessions with optional Redis-backed state.
- Security middleware, origin validation, rate limiting and restrictive response headers.
- Structured audit events and operational metrics.

---

## Local development

```bash
make dev
```

Starts local development containers with hot reload for both services.

- Backend: `http://127.0.0.1:8080/health`
- Frontend: `http://127.0.0.1:3000`

```bash
docker compose -f docker-compose.yaml -f docker-compose.dev.yaml up --build
```

Required Dockerfiles:

| File | Purpose |
|---|---|
| `Dockerfile` | Production multi-stage build for `cmd/gateway` |
| `Dockerfile.dev` | Backend dev image with `air` hot reload |
| `web/Dockerfile` | Production Next.js build |
| `web/Dockerfile.dev` | Frontend dev image |

---

## Project layout

| Path | Content |
|---|---|
| `cmd/gateway` | Go service entrypoint |
| `internal` | Internal application packages |
| `pkg` | Reusable public packages |
| `web` | Next.js frontend |
| `.deploy/helm` | Helm chart and deployment defaults |
| `hack` | Helper scripts and local tooling |
| `configs` | Default runtime configuration |
| `api` | API contracts |
| `docs` | Architecture and operational notes |

---

## Make targets

| Target | Description |
|---|---|
| `make dev` | Run local development stack with hot reload |
| `make build` | Build backend binary and frontend dependencies |
| `make test` | Run backend and frontend tests |
| `make lint` | Backend and frontend lint |
| `make k8s-run` | Install Helm chart into `admin-gateway` namespace |
| `make k8s-stop` | Remove `admin-gateway` namespace |

---

## Full configuration reference

All settings are read from `configs/config.yaml` and can be overridden with environment variables using the `GATEWAY_` prefix and `.` → `_` replacement (e.g. `GATEWAY_AUTH_ENABLED=true`).

### server

| Key | Default | Description |
|---|---|---|
| `server.host` | `0.0.0.0` | Bind address |
| `server.port` | `8080` | HTTP listen port |
| `server.read_timeout` | `5s` | Maximum duration to read the full request |
| `server.write_timeout` | `10s` | Maximum duration to write the response |
| `server.idle_timeout` | `120s` | Keep-alive idle timeout |

### app / logging / instance

| Key | Default | Description |
|---|---|---|
| `app.name` | `admin-gateway` | Application name (used in logs and metrics) |
| `app.environment` | `development` | Deployment environment tag |
| `logging.level` | `info` | Log level: `debug`, `info`, `warn`, `error` |
| `instance` | `local` | Instance identifier for distributed tracing |

### kubernetes

| Key | Default | Description |
|---|---|---|
| `kubernetes.enabled` | `true` | Enable Kubernetes client and service discovery |
| `kubernetes.retry_max` | `5` | Connection retry attempts on startup |
| `kubernetes.retry_delay` | `1s` | Delay between retry attempts |
| `kubernetes.connect_timeout` | `5s` | Kubernetes API initial connect timeout |
| `kubernetes.master_url` | `""` | Override API server URL (empty = in-cluster) |
| `kubernetes.kubeconfig` | `""` | Path to kubeconfig (empty = in-cluster) |
| `kubernetes.informer_watchdog_enabled` | `true` | Restart stale informers automatically |
| `kubernetes.informer_watchdog_interval` | `1m` | How often to check informer health |
| `kubernetes.informer_watchdog_stale_after` | `2m` | Threshold before an informer is considered stale |

### auth

| Key | Default | Description |
|---|---|---|
| `auth.enabled` | `false` | Enable OIDC authentication |
| `auth.default_provider` | `""` | Which named provider to use by default |
| `auth.issuer_url` | `https://accounts.google.com` | OIDC issuer URL |
| `auth.client_id` | `""` | OAuth2 client ID |
| `auth.client_secret` | `""` | OAuth2 client secret |
| `auth.redirect_url` | `http://localhost:8080/api/auth/callback` | OAuth2 redirect URI (must be registered with provider) |
| `auth.cookie_secret` | `""` | Cookie signing secret (≥ 32 bytes) |
| `auth.csrf_secret` | `""` | CSRF token secret (defaults to `cookie_secret`) |
| `auth.session_ttl` | `24h` | Authenticated session lifetime |
| `auth.allowed_domains` | `[example.org, example.com, example.net]` | Only users from these email domains are accepted |
| `auth.cookie_secure` | `false` | Set `true` when running behind HTTPS |
| `auth.success_redirect` | `/` | Where to redirect after successful login |
| `auth.logout_redirect` | `/` | Where to redirect after logout |
| `auth.providers_json` | `""` | JSON blob for multi-provider config (alternative to `providers` map) |

Multiple OIDC providers can be registered under `auth.providers`:

```yaml
auth:
  enabled: true
  default_provider: google
  providers:
    google:
      issuer_url: https://accounts.google.com
      client_id: ...
      client_secret: ...
      redirect_url: https://gateway.example.com/api/auth/callback
```

Auth endpoints: `GET /api/auth/login`, `GET /api/auth/callback`, `POST /api/auth/logout`, `GET /api/auth/me`, `GET /api/me`.

### rbac

| Key | Default | Description |
|---|---|---|
| `rbac.enabled` | `false` | Enable role-based access control |
| `rbac.default_role` | `""` | Role assigned to authenticated users without an explicit mapping (`developer`, `viewer`, or custom) |
| `rbac.users` | `[]` | Per-user role overrides |

```yaml
rbac:
  enabled: true
  default_role: developer
  users:
    - email: admin@example.com
      role: admin
    - email: viewer@example.com
      role: viewer
      teams: [frontend]
```

### proxy

| Key | Default | Description |
|---|---|---|
| `proxy.enabled` | `true` | Enable the reverse-proxy engine |
| `proxy.base_path` | `/api/proxy` | Base path prefix for generic proxy routes |
| `proxy.admin_route_mode` | `path-prefix` | Routing mode: `path-prefix` or `subdomain` |
| `proxy.admin_route_host` | `admin.tools.example.com` | Base host used in subdomain mode |
| `proxy.admin_tools_cookie_domain` | `admin.tools.example.com` | Cookie domain rewrite for proxied admin UIs |
| `proxy.request_timeout` | `30s` | Total request timeout per proxy call |
| `proxy.dial_timeout` | `5s` | TCP connect timeout to upstream |
| `proxy.response_header_timeout` | `10s` | Timeout waiting for upstream response headers |
| `proxy.idle_conn_timeout` | `90s` | How long idle keep-alive connections persist |
| `proxy.keep_alive` | `30s` | TCP keep-alive interval for upstream connections |
| `proxy.max_idle_conns` | `100` | Maximum idle connections across all upstreams |
| `proxy.max_conns_per_host` | `20` | Maximum connections per upstream host |
| `proxy.route_cache_ttl` | `5s` | How often proxy routes are refreshed from discovery |

Proxy URL patterns:
- `/proxy/{tool}/{environment}/{path…}` — admin tool shorthand
- `/api/proxy/{environment}/{service}/{path…}` — legacy compatibility
- `/rabbitmq/{environment}/{path…}` — RabbitMQ management shortcut
- `GET /proxy/routes` or `GET /api/proxy/routes` — current route map

### security

| Key | Default | Description |
|---|---|---|
| `security.enabled` | `true` | Enable security middleware chain |
| `security.trusted_origins` | `[]` | Origins allowed to make state-changing requests |
| `security.require_origin` | `true` | Reject state-changing requests without `Origin` header |
| `security.bypass_no_origin` | `false` | Allow requests without `Origin` header (disable only in dev) |
| `security.max_header_name_length` | `128` | Maximum allowed header name length |
| `security.max_header_value_length` | `8192` | Maximum allowed header value length |
| `security.hsts_seconds` | `31536000` | `Strict-Transport-Security` max-age in seconds (0 = disabled) |
| `security.csp` | *(strict default)* | `Content-Security-Policy` header value |
| `security.frame_options` | `DENY` | `X-Frame-Options` header value |
| `security.referrer_policy` | `no-referrer` | `Referrer-Policy` header value |
| `security.permissions_policy` | *(restrictive default)* | `Permissions-Policy` header value |
| `security.content_type_nosniff` | `true` | Send `X-Content-Type-Options: nosniff` |
| `security.rate_limit.enabled` | `true` | Enable in-memory rate limiting |
| `security.rate_limit.requests_per_minute` | `300` | Request rate limit per client |
| `security.rate_limit.burst` | `120` | Burst allowance above the rate limit |

### session

Short-lived admin launch tokens (MySQL, MongoDB, Redis, PostgreSQL, RabbitMQ sessions) are stored through the session backend. Use `redis` in multi-replica deployments.

| Key | Default | Description |
|---|---|---|
| `session.backend` | `memory` | Backend: `memory` or `redis` |
| `session.key_prefix` | `admin-gateway` | Prefix for all session keys |
| `session.redis.address` | `redis:6379` | Redis address (`host:port`) |
| `session.redis.username` | `""` | Redis ACL username (Redis 6+) |
| `session.redis.password` | `""` | Redis password |
| `session.redis.db` | `0` | Redis database index |
| `session.redis.tls` | `false` | Enable TLS for Redis connection |

### secrets

Credentials for admin consoles are read through a provider-based secret broker (currently Kubernetes Secrets; extensible to Vault, AWS Secrets Manager, GCP Secret Manager).

| Key | Default | Description |
|---|---|---|
| `secrets.cache_ttl` | `5m` | How long secret values are cached in memory before re-fetching |

### audit

| Key | Default | Description |
|---|---|---|
| `audit.enabled` | `true` | Emit structured audit events |
| `audit.buffer_size` | `1024` | In-memory audit event buffer size |
| `audit.http_endpoint` | `""` | Optional HTTP sink URL (Loki gateway, OpenSearch, Kafka bridge) |
| `audit.http_timeout` | `3s` | HTTP sink request timeout |
| `audit.http_headers` | `{}` | Extra headers for the HTTP sink (e.g. auth tokens) |

### discovery

| Key | Default | Description |
|---|---|---|
| `discovery.grouping.enabled` | `false` | Group multi-namespace environments by name prefix |
| `discovery.grouping.separator` | `-` | Separator character used in prefix grouping |

---

### mysql\_console

On-demand phpMyAdmin proxy for MySQL. Credentials are injected into every proxied request as query parameters — the user never sees the phpMyAdmin login form.

| Key | Default | Description |
|---|---|---|
| `mysql_console.enabled` | `false` | Enable MySQL console |
| `mysql_console.phpmyadmin_service` | `""` | K8s Service name of the shared phpMyAdmin instance |
| `mysql_console.phpmyadmin_namespace` | `""` | Namespace where phpMyAdmin runs |
| `mysql_console.phpmyadmin_port` | `80` | phpMyAdmin service port |
| `mysql_console.pod_namespace` | `""` | Namespace to use when reading K8s secrets (defaults to `POD_NAMESPACE` env var) |
| `mysql_console.secret_namespace` | `""` | Override namespace for credential secrets |
| `mysql_console.secret_name` | `""` | Fixed secret name (takes precedence over template) |
| `mysql_console.secret_name_template` | `""` | Go template for secret name; variables: `{{.Environment}}`, `{{.Namespace}}`, `{{.Env}}` |
| `mysql_console.secret_user_key` | `username` | Key in the secret that holds the MySQL username |
| `mysql_console.secret_password_key` | `password` | Key in the secret that holds the MySQL password |
| `mysql_console.session_ttl` | `10m` | Launch session lifetime |

API:
- `POST /api/admin/mysql/console/{environment}/launch` — returns `{url, environment, server, expiresAt}`
- `GET /api/admin/mysql/console/{environment}/proxy?token=…` — proxied phpMyAdmin

---

### mongo\_console

Spawns a per-environment `mongo-express` Deployment + Service on demand. Credentials are passed as container env vars. Idle instances are cleaned up automatically.

| Key | Default | Description |
|---|---|---|
| `mongo_console.enabled` | `false` | Enable MongoDB console |
| `mongo_console.pod_namespace` | `""` | Namespace to spawn instances into |
| `mongo_console.secret_namespace` | `""` | Override namespace for credential secrets |
| `mongo_console.image` | `mongo-express:1.0.2-20` | mongo-express container image |
| `mongo_console.image_pull_policy` | `IfNotPresent` | Image pull policy |
| `mongo_console.mongo_port` | `27017` | MongoDB port inside the namespace |
| `mongo_console.mongo_database` | `admin` | Authentication database |
| `mongo_console.secret_name` | `""` | Fixed secret name |
| `mongo_console.secret_name_template` | `""` | Go template for secret name |
| `mongo_console.secret_user_key` | `username` | Secret key for username |
| `mongo_console.secret_password_key` | `password` | Secret key for password |
| `mongo_console.secret_database_key` | `""` | Secret key for database (optional) |
| `mongo_console.session_ttl` | `10m` | Session lifetime |
| `mongo_console.idle_timeout` | `15m` | Destroy instance after this much idle time |
| `mongo_console.cleanup_interval` | `30s` | How often the cleanup loop runs |
| `mongo_console.readiness_timeout` | `60s` | Maximum wait for instance to become ready |

API:
- `POST /api/admin/mongodb/console/{environment}/launch`
- `GET /api/admin/mongodb/console/{environment}/proxy?token=…`

---

### rabbitmq\_console

Proxies to the RabbitMQ management UI built into every RabbitMQ node (port 15672). An `Authorization: Basic` header is injected per request — no login form appears.

| Key | Default | Description |
|---|---|---|
| `rabbitmq_console.enabled` | `false` | Enable RabbitMQ console |
| `rabbitmq_console.secret_name` | `""` | Fixed secret name |
| `rabbitmq_console.secret_name_template` | `""` | Go template for secret name |
| `rabbitmq_console.secret_namespace` | `""` | Override namespace for credential secrets |
| `rabbitmq_console.secret_user_key` | `username` | Optional secret key for username; falls back to `rabbitmq_console.default_username` when absent |
| `rabbitmq_console.secret_password_key` | `rabbitmq-password` | Secret key for password |
| `rabbitmq_console.default_username` | `user` | Username used when the username key is absent |
| `rabbitmq_console.session_ttl` | `10m` | Session lifetime |

API:
- `POST /api/admin/rabbitmq/console/{environment}/launch`
- `GET /rabbitmq/{environment}?token=…` — proxied management UI

---

### redis\_console

Spawns a per-environment [Redis Commander](https://github.com/joeferner/redis-commander) Deployment + Service on demand. Connection string (including optional password) is passed as a container env var. Supports Redis 6+ ACL username.

| Key | Default | Description |
|---|---|---|
| `redis_console.enabled` | `false` | Enable Redis console |
| `redis_console.pod_namespace` | `""` | Namespace to spawn instances into |
| `redis_console.secret_namespace` | `""` | Override namespace for credential secrets |
| `redis_console.image` | `ghcr.io/joeferner/redis-commander:0.9.1` | Redis Commander image |
| `redis_console.image_pull_policy` | `IfNotPresent` | Image pull policy |
| `redis_console.redis_port` | `6379` | Redis port inside the namespace |
| `redis_console.secret_name` | `""` | Fixed secret name (takes precedence over template) |
| `redis_console.secret_name_template` | `""` | Go template for secret name; variables: `{{.Environment}}`, `{{.Namespace}}`, `{{.Env}}` |
| `redis_console.secret_password_key` | `password` | Secret key for Redis password (optional — Redis without auth is supported) |
| `redis_console.secret_username_key` | `username` | Secret key for Redis ACL username (Redis 6+, optional) |
| `redis_console.session_ttl` | `10m` | Session lifetime |
| `redis_console.idle_timeout` | `15m` | Destroy instance after this much idle time |
| `redis_console.cleanup_interval` | `30s` | How often the cleanup loop runs |
| `redis_console.readiness_timeout` | `60s` | Maximum wait for instance to become ready |

No secret configured → Redis Commander connects without authentication. Password configured → injected as `REDIS_HOSTS=local:{host}:{port}:0:{password}`.

API:
- `POST /api/admin/redis/console/{environment}/launch`
- `GET /api/admin/redis/console/{environment}/proxy?token=…`

Example config:

```yaml
redis_console:
  enabled: true
  secret_name_template: "{{ .Environment }}-redis-credentials"
  secret_password_key: password
  session_ttl: 10m
  idle_timeout: 15m
```

---

### postgresql\_console

Spawns a per-environment [pgweb](https://github.com/sosedoff/pgweb) Deployment + Service on demand. The full `DATABASE_URL` is assembled from credentials and passed as a container env var.

| Key | Default | Description |
|---|---|---|
| `postgresql_console.enabled` | `false` | Enable PostgreSQL console |
| `postgresql_console.pod_namespace` | `""` | Namespace to spawn instances into |
| `postgresql_console.secret_namespace` | `""` | Override namespace for credential secrets |
| `postgresql_console.image` | `sosedoff/pgweb:latest` | pgweb container image |
| `postgresql_console.image_pull_policy` | `IfNotPresent` | Image pull policy |
| `postgresql_console.pg_port` | `5432` | PostgreSQL port inside the namespace |
| `postgresql_console.default_database` | `postgres` | Database to connect to when secret has no `database` key |
| `postgresql_console.secret_name` | `""` | Fixed secret name |
| `postgresql_console.secret_name_template` | `""` | Go template for secret name |
| `postgresql_console.secret_user_key` | `username` | Secret key for PostgreSQL username |
| `postgresql_console.secret_password_key` | `password` | Secret key for PostgreSQL password |
| `postgresql_console.secret_database_key` | `database` | Secret key for target database name (optional) |
| `postgresql_console.session_ttl` | `10m` | Session lifetime |
| `postgresql_console.idle_timeout` | `15m` | Destroy instance after this much idle time |
| `postgresql_console.cleanup_interval` | `30s` | How often the cleanup loop runs |
| `postgresql_console.readiness_timeout` | `60s` | Maximum wait for instance to become ready |

Credentials are **required** for PostgreSQL — launch fails if the secret cannot be resolved.  
Connection string format: `postgres://user:pass@host:port/db?sslmode=disable`.

API:
- `POST /api/admin/postgresql/console/{environment}/launch`
- `GET /api/admin/postgresql/console/{environment}/proxy?token=…`

Example config:

```yaml
postgresql_console:
  enabled: true
  secret_name_template: "{{ .Environment }}-pg-credentials"
  secret_user_key: username
  secret_password_key: password
  secret_database_key: database
  default_database: postgres
  session_ttl: 10m
  idle_timeout: 15m
```

---

### memcached\_console

Built-in stats viewer — no Kubernetes deployment required. The gateway connects directly to the Memcached ASCII protocol, collects `stats` output, and renders a self-contained HTML page. Memcached does not require authentication.

| Key | Default | Description |
|---|---|---|
| `memcached_console.enabled` | `false` | Enable Memcached stats viewer |
| `memcached_console.memcached_port` | `11211` | Default Memcached port (overridden by the discovered service port) |
| `memcached_console.connect_timeout` | `3s` | TCP connection timeout |
| `memcached_console.read_timeout` | `5s` | Timeout for reading the stats response |

API:
- `GET /api/admin/memcached/{environment}/stats` — live stats HTML page (auto-refreshable)

Example config:

```yaml
memcached_console:
  enabled: true
  connect_timeout: 3s
  read_timeout: 5s
```

---

## Admin consoles overview

| Database | Tool | Mechanism | Auth injection |
|---|---|---|---|
| MySQL | phpMyAdmin (pre-deployed) | Session proxy | `pma_username` / `pma_password` query params |
| MongoDB | mongo-express (spawned) | K8s Deployment per env | Credentials in container env vars |
| RabbitMQ | Built-in management UI | Session proxy | `Authorization: Basic` header |
| Redis | Redis Commander (spawned) | K8s Deployment per env | `REDIS_HOSTS` env var |
| PostgreSQL | pgweb (spawned) | K8s Deployment per env | `DATABASE_URL` env var |
| Memcached | Built-in stats page | Direct TCP | N/A (no auth) |

Spawned instances (MongoDB, Redis, PostgreSQL) are cleaned up after `idle_timeout` with no active sessions. The button to open each console appears in the environment detail page as soon as the corresponding service is discovered in the namespace.

---

## Service discovery labels

Service discovery works in two modes.

**Automatic** (no chart changes required): recognises standard Helm/Bitnami labels, service names, and ports for MySQL, MongoDB, RabbitMQ, Redis, PostgreSQL, Memcached, phpMyAdmin, mongo-express, and RabbitMQ management.

**Explicit** (optional): `envpilot.io/*` labels take precedence:

```yaml
metadata:
  labels:
    envpilot.io/admin-ui: "true"
    envpilot.io/tool: "mongodb"
  annotations:
    envpilot.io/proxy-port: "8081"
    envpilot.io/proxy-scheme: "http"
    envpilot.io/display-name: "Mongo Express"
```

Supported `envpilot.io/tool` values: `mysql`, `mongodb`, `rabbitmq`, `redis`, `postgresql`.

---

## Generic reverse proxy

The gateway ships a dynamic reverse-proxy engine with:

- Upstream selection from Kubernetes service discovery (`environment` + `kind/name`)
- Path rewriting, `X-Forwarded-*` headers, HTTP + WebSocket
- Configurable transport timeouts
- HTML response rewriting for proxied admin UIs (base href injection, URL rewriting, cookie path rewriting)
- External `Location` redirects are preserved; only cluster-internal IP / `.cluster.local` redirects are rewritten through the gateway

Route endpoints:
```
GET /proxy/{tool}/{environment}/{path…}
GET /api/proxy/{environment}/{service}/{path…}
GET /rabbitmq/{environment}/{path…}
GET /proxy/routes
GET /api/proxy/routes
```

---

## Distributed sessions

Use `session.backend: redis` in multi-replica deployments. All console launch sessions (MySQL, MongoDB, Redis, PostgreSQL, RabbitMQ) are stored in the session backend so they survive pod restarts and can be served by any replica.

```yaml
session:
  backend: redis
  keyPrefix: admin-gateway
  redis:
    address: redis.admin-gateway.svc.cluster.local:6379
    db: 0
    tls: false
```

---

## Secret broker

Admin tool credentials are fetched through a provider-based secret broker. The current provider is Kubernetes Secrets. The interface is intentionally provider-neutral for future Vault / AWS Secrets Manager / GCP Secret Manager integrations.

Supported credential consumers: MySQL, MongoDB, RabbitMQ, Redis, PostgreSQL. Secret values are never logged — only namespace, name, and key names appear in audit output.

```yaml
secrets:
  cache_ttl: 5m
```

---

## Audit platform

The gateway emits structured audit events for: authentication, environment access, admin UI discovery, proxy requests, RBAC denials. Events include correlation IDs, user identity, environment, tool, action, outcome, status, and metadata. Credentials are never included.

Default: events go to JSON application logs (Loki/OpenSearch-collectable). Optional HTTP sink for streaming to a collector:

```yaml
audit:
  enabled: true
  http_endpoint: "https://collector.example.com/ingest"
  http_timeout: 3s
  http_headers:
    Authorization: "Bearer <token>"
```

---

## Security hardening

Security middleware chain:

- Response hardening headers: `CSP`, `X-Frame-Options`, `Referrer-Policy`, `X-Content-Type-Options`, `Permissions-Policy`, optional HSTS
- Request header sanitization
- Origin checks on state-changing requests
- In-memory rate limiting per client
- Proxy path validation

CSP and other headers are relaxed automatically for proxied admin UIs (phpMyAdmin, RabbitMQ management, Redis Commander, pgweb) so their inline scripts and frames work correctly.

---

## Frontend authentication integration

The Next.js frontend uses the backend cookie session API:

- `AuthContext` provider in `web/lib/auth.tsx`
- Session persistence via `GET /api/me` on bootstrap
- Login: redirect to `GET /api/auth/login`
- CSRF-protected logout: `POST /api/auth/logout`
- Protected pages via `web/components/ProtectedRoute.tsx`
- No tokens stored in `localStorage` / `sessionStorage`

Frontend env vars:

| Variable | Description |
|---|---|
| `NEXT_PUBLIC_GATEWAY_API_URL` | API base URL (default: same origin) |
| `NEXT_PUBLIC_API_BASE` | Alias for `NEXT_PUBLIC_GATEWAY_API_URL` |
| `NEXT_PUBLIC_ENABLE_DEV_MODE_BANNER` | Set `true` in local dev to show the auth-disabled warning banner |

---

## Helm chart

The chart supports separate image repositories for API and web:

```yaml
image:
  repository: 000000000000.dkr.ecr.eu-central-1.amazonaws.com/tools/admin-gateway
  name: api

web:
  enabled: true
  image:
    repository: 000000000000.dkr.ecr.eu-central-1.amazonaws.com/tools/admin-gateway
    name: web
```

Production controls:

```yaml
autoscaling:
  enabled: true
  minReplicas: 2
  maxReplicas: 10
  targetCPUUtilizationPercentage: 70

podDisruptionBudget:
  enabled: true
  minAvailable: 1

serviceMonitor:
  enabled: true
  path: /metrics

networkPolicy:
  enabled: true
  ingress:
    - ports:
        - protocol: TCP
          port: 8080
  egress:
    - ports:
        - protocol: TCP
          port: 443
        - protocol: UDP
          port: 53
```

The gateway service account is granted `pods` read and `pods/log` read for the embedded log viewer, and `deployments` + `services` + `configmaps` create/delete/get for spawning on-demand admin consoles (MongoDB, Redis, PostgreSQL, MySQL session config).
