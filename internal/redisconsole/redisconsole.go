package redisconsole

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"path"
	"sort"
	"strconv"
	"strings"
	"text/template"
	"time"

	"github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/config"
	"github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/console"
	"github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/environment"
	logging "github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/logging"
	secretbroker "github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/secretbroker"
	sessionstore "github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/session"
	"go.uber.org/zap"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	kubernetes "k8s.io/client-go/kubernetes"
)

const (
	redisCommanderServicePort int32 = 80
	redisCommanderTargetPort  int32 = 8081
	redisSessionCookie              = "redis_token"
	redisSessionScriptCookie        = "redis_token_js"
)

type getSecretFunc func(namespace, name string) (*corev1.Secret, error)
type listServicesFunc func(environment string) []environment.Service
type environmentExistsFunc func(name string) bool

type session struct {
	Environment string    `json:"environment"`
	Host        string    `json:"host"`
	Port        int32     `json:"port"`
	ExpiresAt   time.Time `json:"expiresAt"`
	LastAccess  time.Time `json:"lastAccess"`
}

type Handler struct {
	console.SpawnedBase
	cfg               config.RedisConsoleConfig
	listServices      listServicesFunc
	environmentExists environmentExistsFunc
	getSecret         getSecretFunc
	secretBroker      *secretbroker.Broker
	nameTemplate      *template.Template
}

type LaunchResponse struct {
	URL         string `json:"url"`
	Environment string `json:"environment"`
	Server      string `json:"server"`
	ExpiresAt   string `json:"expiresAt"`
}

type Config struct {
	ConsoleConfig     config.RedisConsoleConfig
	ListServices      listServicesFunc
	EnvironmentExists environmentExistsFunc
	GetSecret         getSecretFunc
	SecretBroker      *secretbroker.Broker
	SessionStore      sessionstore.Store
	Kubernetes        kubernetes.Interface
	Logger            *zap.Logger
}

func New(cfg Config) (*Handler, error) {
	consoleConfig := cfg.ConsoleConfig
	if strings.TrimSpace(consoleConfig.SecretName) == "" &&
		strings.TrimSpace(consoleConfig.SecretNameTemplate) == "" {
		consoleConfig.SecretName = "redis"
	}
	if strings.TrimSpace(consoleConfig.SecretPasswordKey) == "" {
		consoleConfig.SecretPasswordKey = "redis-password"
	}
	if strings.TrimSpace(consoleConfig.SecretUsernameKey) == "" {
		consoleConfig.SecretUsernameKey = "username"
	}

	sessionTTL := 10 * time.Minute
	if consoleConfig.SessionTTL != "" {
		parsed, err := time.ParseDuration(consoleConfig.SessionTTL)
		if err != nil {
			return nil, fmt.Errorf("invalid redis_console.session_ttl: %w", err)
		}
		if parsed <= 0 {
			return nil, fmt.Errorf("redis_console.session_ttl must be positive")
		}
		sessionTTL = parsed
	}

	idleTimeout := 15 * time.Minute
	if consoleConfig.IdleTimeout != "" {
		parsed, err := time.ParseDuration(consoleConfig.IdleTimeout)
		if err != nil {
			return nil, fmt.Errorf("invalid redis_console.idle_timeout: %w", err)
		}
		if parsed <= 0 {
			return nil, fmt.Errorf("redis_console.idle_timeout must be positive")
		}
		idleTimeout = parsed
	}

	cleanupInterval := 30 * time.Second
	if consoleConfig.CleanupInterval != "" {
		parsed, err := time.ParseDuration(consoleConfig.CleanupInterval)
		if err != nil {
			return nil, fmt.Errorf("invalid redis_console.cleanup_interval: %w", err)
		}
		if parsed <= 0 {
			return nil, fmt.Errorf("redis_console.cleanup_interval must be positive")
		}
		cleanupInterval = parsed
	}

	readinessTimeout := 60 * time.Second
	if consoleConfig.ReadinessTimeout != "" {
		parsed, err := time.ParseDuration(consoleConfig.ReadinessTimeout)
		if err != nil {
			return nil, fmt.Errorf("invalid redis_console.readiness_timeout: %w", err)
		}
		if parsed <= 0 {
			return nil, fmt.Errorf("redis_console.readiness_timeout must be positive")
		}
		readinessTimeout = parsed
	}

	if cfg.Kubernetes == nil {
		return nil, fmt.Errorf("redis console requires kubernetes client")
	}

	logger := cfg.Logger
	if logger == nil {
		logger = zap.NewNop()
	}

	var nameTemplate *template.Template
	if strings.TrimSpace(consoleConfig.SecretNameTemplate) != "" {
		tmpl, err := template.New("redis_secret_name").Parse(consoleConfig.SecretNameTemplate)
		if err != nil {
			return nil, fmt.Errorf("invalid redis_console.secret_name_template: %w", err)
		}
		nameTemplate = tmpl
	}
	if consoleConfig.Enabled &&
		strings.TrimSpace(consoleConfig.SecretName) == "" &&
		strings.TrimSpace(consoleConfig.SecretNameTemplate) == "" {
		logger.Warn("redis_console: no secret_name or secret_name_template configured; Open Redis will return 424 for all environments")
	}

	return &Handler{
		cfg:               consoleConfig,
		listServices:      cfg.ListServices,
		environmentExists: cfg.EnvironmentExists,
		getSecret:         cfg.GetSecret,
		secretBroker:      cfg.SecretBroker,
		SpawnedBase: console.SpawnedBase{
			K8s:                 cfg.Kubernetes,
			Logger:              logger,
			SessionStore:        nonNilSessionStore(cfg.SessionStore),
			Instances:           map[string]*console.Instance{},
			SessionTTL:          sessionTTL,
			IdleTimeout:         idleTimeout,
			CleanupInterval:     cleanupInterval,
			ReadinessTimeout:    readinessTimeout,
			TerminationTimeout:  10 * time.Second,
			SessionPrefix:       sessionPrefix,
			ReadyErrorPrefix:    "redis console",
			LogReadyDiagnostics: true,
		},
		nameTemplate: nameTemplate,
	}, nil
}

func (h *Handler) Start(ctx context.Context) {
	h.SpawnedBase.Start(ctx, h.cleanupInactive)
}

func (h *Handler) CreateLaunchHandler(w http.ResponseWriter, r *http.Request, environmentName string) {
	logger := logging.FromRequest(r, h.Logger)
	if !h.cfg.Enabled {
		console.ErrorResponse(w, http.StatusServiceUnavailable, "redis console is disabled")
		return
	}

	environmentName = strings.TrimSpace(environmentName)
	if environmentName == "" {
		console.ErrorResponse(w, http.StatusBadRequest, "environment is required")
		return
	}
	if !h.hasCredentialConfig() {
		redisCredentialsErrorResponse(w)
		return
	}

	inst, err := h.ensureInstance(r.Context(), environmentName, false)
	if err != nil {
		logger.Warn("redis console launch failed", zap.Error(err), zap.String("environment", environmentName))
		switch {
		case errors.Is(err, errNoEnvironment):
			console.ErrorResponse(w, http.StatusNotFound, err.Error())
		case errors.Is(err, errNoRedisService):
			console.ErrorResponse(w, http.StatusNotFound, err.Error())
		case errors.Is(err, errNoSecretName), errors.Is(err, errNoCredentials):
			redisCredentialsErrorResponse(w)
		default:
			logger.Error("redis console instance failed",
				zap.Error(err),
				zap.String("environment", environmentName),
			)
			console.ErrorResponse(w, http.StatusServiceUnavailable, "redis console is unavailable")
		}
		return
	}

	token, err := console.NewToken()
	if err != nil {
		console.ErrorResponse(w, http.StatusInternalServerError, "failed to create console session")
		return
	}

	now := time.Now().UTC()
	if err := h.storeSession(r.Context(), token, session{
		Environment: environmentName,
		Host:        inst.Host,
		Port:        inst.Port,
		ExpiresAt:   now.Add(h.SessionTTL),
		LastAccess:  now,
	}); err != nil {
		logger.Warn("failed to store redis console session", zap.Error(err))
		console.ErrorResponse(w, http.StatusInternalServerError, "failed to create console session")
		return
	}

	response := LaunchResponse{
		URL:         "/api/admin/redis/console/" + url.PathEscape(environmentName) + "/proxy/?token=" + url.QueryEscape(token),
		Environment: environmentName,
		Server:      inst.Host,
		ExpiresAt:   now.Add(h.SessionTTL).Format(time.RFC3339),
	}

	logger.Info("created redis console session", zap.String("environment", environmentName), zap.String("instance", inst.Deployment))

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(response)
}

func redisCredentialsErrorResponse(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusFailedDependency)
	_ = json.NewEncoder(w).Encode(map[string]string{
		"error": "redis credentials not available",
		"hint":  "configure redis_console.secret_name or redis_console.secret_name_template in gateway config",
	})
}

func (h *Handler) ProxyHandler(w http.ResponseWriter, r *http.Request, environmentName string) {
	logger := logging.FromRequest(r, h.Logger)
	if !h.cfg.Enabled {
		console.ErrorResponse(w, http.StatusServiceUnavailable, "redis console is disabled")
		return
	}

	environmentName = strings.TrimSpace(environmentName)
	if environmentName == "" {
		console.ErrorResponse(w, http.StatusBadRequest, "environment is required")
		return
	}

	routePrefix := "/api/admin/redis/console/" + url.PathEscape(environmentName) + "/proxy"
	if r.URL.Path == routePrefix {
		redirect := *r.URL
		redirect.Path = routePrefix + "/"
		http.Redirect(w, r, redirect.String(), http.StatusTemporaryRedirect)
		return
	}

	queryToken := strings.TrimSpace(r.URL.Query().Get("token"))
	token := queryToken
	if token == "" {
		if cookie, cookieErr := r.Cookie(redisSessionCookie); cookieErr == nil {
			token = strings.TrimSpace(cookie.Value)
		}
	}
	if token == "" {
		token = strings.TrimSpace(r.Header.Get("X-Redis-Token"))
	}
	var inst *console.Instance
	var err error
	if token == "" {
		existing, ok := h.GetInstance(environmentName)
		if !ok {
			console.ErrorResponse(w, http.StatusBadRequest, "token is required")
			return
		}
		inst = existing
	} else {
		s, ok := h.getSession(token)
		if !ok {
			console.ErrorResponse(w, http.StatusUnauthorized, "invalid or expired token")
			return
		}
		if s.Environment != environmentName {
			console.ErrorResponse(w, http.StatusForbidden, "token environment mismatch")
			return
		}

		inst, err = h.ensureInstance(r.Context(), environmentName, true)
		if err != nil {
			logger.Warn("redis console proxy bootstrap failed", zap.Error(err))
			console.ErrorResponse(w, http.StatusServiceUnavailable, "redis console is unavailable")
			return
		}
		h.touchSession(token)
		if queryToken != "" {
			setRedisSessionCookie(w, routePrefix, token, h.SessionTTL)
			clean := *r.URL
			clean.Path = routePrefix + "/"
			query := clean.Query()
			query.Del("token")
			clean.RawQuery = query.Encode()
			http.Redirect(w, r, clean.String(), http.StatusTemporaryRedirect)
			return
		}
		setRedisSessionCookie(w, routePrefix, token, h.SessionTTL)
	}

	h.TouchInstance(environmentName, time.Now().UTC())

	target := &url.URL{
		Scheme: "http",
		Host:   net.JoinHostPort(inst.Host, strconv.Itoa(int(inst.Port))),
	}

	proxy := &httputil.ReverseProxy{
		Director: func(req *http.Request) {
			req.URL.Scheme = target.Scheme
			req.URL.Host = target.Host
			req.Host = target.Host

			req.URL.Path = normalizeRedisCommanderUpstreamPath(req.URL.Path, routePrefix)
			if strings.HasSuffix(r.URL.Path, "/") && !strings.HasSuffix(req.URL.Path, "/") {
				req.URL.Path += "/"
			}
			req.URL.RawPath = ""
			req.RequestURI = ""
			query := req.URL.Query()
			if queryToken != "" {
				query.Del("token")
			}
			req.URL.RawQuery = query.Encode()
			console.SetForwardHeaders(req, r.RemoteAddr)
			req.Header.Set("X-Forwarded-Prefix", routePrefix)
			req.Header.Set("X-Script-Name", routePrefix)
		},
		ErrorHandler: func(writer http.ResponseWriter, request *http.Request, err error) {
			logging.FromRequest(request, h.Logger).Warn("redis console proxy error", zap.Error(err))
			console.ErrorResponse(writer, http.StatusBadGateway, "redis console proxy request failed")
		},
		ModifyResponse: func(resp *http.Response) error {
			if !shouldRewriteRedisCommanderHTML(resp) {
				return nil
			}
			body, err := io.ReadAll(resp.Body)
			if err != nil {
				return err
			}
			_ = resp.Body.Close()
			rewritten := rewriteRedisCommanderHTML(string(body), routePrefix)
			resp.Body = io.NopCloser(bytes.NewReader(rewritten))
			resp.ContentLength = int64(len(rewritten))
			resp.Header.Set("Content-Length", strconv.Itoa(len(rewritten)))
			resp.Header.Del("Content-Encoding")
			resp.Header.Del("ETag")
			resp.Header.Del("Last-Modified")
			resp.Header.Set("Cache-Control", "no-store")
			return nil
		},
	}
	proxy.ServeHTTP(w, r)
}

func normalizeRedisCommanderUpstreamPath(requestPath, routePrefix string) string {
	routePrefix = strings.TrimRight(routePrefix, "/")
	if routePrefix == "" {
		return path.Clean("/" + strings.TrimLeft(requestPath, "/"))
	}

	if strings.HasPrefix(requestPath, "/proxy"+routePrefix) {
		requestPath = strings.TrimPrefix(requestPath, "/proxy")
	}
	if requestPath == routePrefix {
		return routePrefix + "/"
	}
	if strings.HasPrefix(requestPath, routePrefix+"/") {
		subpath := strings.TrimPrefix(requestPath, routePrefix)
		if strings.HasPrefix(subpath, routePrefix+"/") {
			requestPath = subpath
		}
		cleaned := path.Clean(requestPath)
		if strings.HasSuffix(requestPath, "/") && !strings.HasSuffix(cleaned, "/") {
			cleaned += "/"
		}
		return cleaned
	}
	if strings.HasPrefix(requestPath, "/") {
		return routePrefix + path.Clean(requestPath)
	}
	return routePrefix + "/" + path.Clean("/"+requestPath)
}

func redisConsoleProxyBasePath(environmentName string) string {
	return "/api/admin/redis/console/" + url.PathEscape(environmentName) + "/proxy/"
}

func setRedisSessionCookie(w http.ResponseWriter, pathPrefix, token string, ttl time.Duration) {
	http.SetCookie(w, &http.Cookie{
		Name:     redisSessionCookie,
		Value:    token,
		Path:     pathPrefix,
		MaxAge:   int(ttl.Seconds()),
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteLaxMode,
	})
	http.SetCookie(w, &http.Cookie{
		Name:     redisSessionScriptCookie,
		Value:    token,
		Path:     pathPrefix,
		MaxAge:   int(ttl.Seconds()),
		HttpOnly: false,
		Secure:   true,
		SameSite: http.SameSiteLaxMode,
	})
}

func shouldRewriteRedisCommanderHTML(resp *http.Response) bool {
	if resp == nil || resp.Body == nil {
		return false
	}
	contentType := strings.ToLower(resp.Header.Get("Content-Type"))
	return strings.Contains(contentType, "text/html")
}

func rewriteRedisCommanderHTML(html, routePrefix string) []byte {
	routePrefix = strings.TrimRight(routePrefix, "/")
	if routePrefix != "" {
		replacer := strings.NewReplacer(
			`href="/`, `href="`+routePrefix+`/`,
			`src="/`, `src="`+routePrefix+`/`,
			`action="/`, `action="`+routePrefix+`/`,
		)
		html = replacer.Replace(html)
	}
	return injectRedisGatewayTokenScript(html, routePrefix)
}

func injectRedisGatewayTokenScript(html, routePrefix string) []byte {
	if strings.Contains(html, "X-Redis-Token") {
		return []byte(html)
	}
	routePrefix = strings.TrimRight(routePrefix, "/")
	script := fmt.Sprintf(`<script>(function(){const cookieName=%q;const routePrefix=%q;const normalizeURL=(value)=>{if(typeof value!=='string'||!routePrefix)return value;if(value.startsWith(routePrefix+'/')||value===routePrefix)return value;if(value.startsWith('/')&&!value.startsWith('//'))return routePrefix+value;return value;};const readToken=()=>{const found=document.cookie.split(';').map((part)=>part.trim()).find((part)=>part.startsWith(cookieName+'='));return found?decodeURIComponent(found.slice(cookieName.length+1)):'';};const withToken=(init)=>{const value=readToken();if(!value)return init;const next=init?Object.assign({},init):{};const headers=new Headers(next.headers||{});headers.set('X-Redis-Token',value);next.headers=headers;return next;};const originalFetch=window.fetch;if(typeof originalFetch==='function'){window.fetch=function(input,init){if(typeof input==='string')input=normalizeURL(input);else if(input&&typeof input.url==='string'&&input.url.startsWith('/'))input=new Request(normalizeURL(input.url),input);return originalFetch.call(this,input,withToken(init));};}const originalOpen=XMLHttpRequest.prototype.open;XMLHttpRequest.prototype.open=function(method,url){arguments[1]=normalizeURL(url);return originalOpen.apply(this,arguments);};const originalSend=XMLHttpRequest.prototype.send;XMLHttpRequest.prototype.send=function(body){const value=readToken();if(value){try{this.setRequestHeader('X-Redis-Token',value);}catch(_){}}return originalSend.call(this,body);};})();</script>`, redisSessionScriptCookie, routePrefix)
	lower := strings.ToLower(html)
	if headStart := strings.Index(lower, "<head"); headStart >= 0 {
		if headClose := strings.Index(lower[headStart:], ">"); headClose >= 0 {
			insertAt := headStart + headClose + 1
			return []byte(html[:insertAt] + script + html[insertAt:])
		}
	}
	if bodyStart := strings.Index(lower, "<body"); bodyStart >= 0 {
		return []byte(html[:bodyStart] + script + html[bodyStart:])
	}
	return []byte(script + html)
}

// ---- instance lifecycle -------------------------------------------------------

func (h *Handler) ensureInstance(ctx context.Context, envName string, waitForReady bool) (*console.Instance, error) {
	if h.environmentExists != nil && !h.environmentExists(envName) {
		return nil, errNoEnvironment
	}

	h.InstanceMu.Lock()
	if cur, ok := h.Instances[envName]; ok {
		cur.LastAccess = time.Now().UTC()
		h.InstanceMu.Unlock()
		if !waitForReady {
			return cur, nil
		}
		return cur, h.WaitForReady(ctx, cur.Namespace, cur.Deployment)
	}
	h.InstanceMu.Unlock()

	redisSvc, err := h.resolveRedisService(envName)
	if err != nil {
		return nil, err
	}

	redisNS := strings.TrimSpace(redisSvc.Namespace)
	if redisNS == "" {
		return nil, errNoRedisService
	}
	redisHost := redisSvc.Name + "." + redisNS + ".svc.cluster.local"
	redisPort := h.cfg.RedisPort
	if redisPort <= 0 {
		redisPort = 6379
	}

	secretName, err := h.resolveSecretName(envName, redisNS)
	if err != nil {
		return nil, err
	}
	credsNS := h.resolveCredentialsNamespace(redisNS)
	password, username, err := h.getCredentials(ctx, envName, credsNS, secretName)
	if err != nil || strings.TrimSpace(password) == "" {
		return nil, errNoCredentials
	}

	instName := instanceName(envName)
	svcName := instanceName(envName)
	spawnNamespace := strings.TrimSpace(h.cfg.PodNamespace)
	if spawnNamespace == "" {
		spawnNamespace = redisNS
	}

	created := &console.Instance{
		Environment: envName,
		Namespace:   spawnNamespace,
		Deployment:  instName,
		Service:     svcName,
		Host:        svcName + "." + spawnNamespace + ".svc.cluster.local",
		Port:        redisCommanderServicePort,
		LastAccess:  time.Now().UTC(),
	}

	if err := h.ensureResources(ctx, created, redisHost, redisPort, password, username); err != nil {
		return nil, err
	}

	h.InstanceMu.Lock()
	if existing, ok := h.Instances[envName]; ok {
		existing.LastAccess = time.Now().UTC()
		h.InstanceMu.Unlock()
		if !waitForReady {
			return existing, nil
		}
		return existing, h.WaitForReady(ctx, existing.Namespace, existing.Deployment)
	}
	h.Instances[envName] = created
	h.InstanceMu.Unlock()

	if !waitForReady {
		return created, nil
	}
	return created, h.WaitForReady(ctx, created.Namespace, created.Deployment)
}

func (h *Handler) ensureResources(ctx context.Context, inst *console.Instance, redisHost string, redisPort int32, password, username string) error {
	rCtx, cancel := context.WithTimeout(ctx, h.ReadinessTimeout)
	defer cancel()

	labels := instanceLabels(inst.Environment)
	replicas := int32(1)
	routePrefix := strings.TrimRight(redisConsoleProxyBasePath(inst.Environment), "/")

	// Build REDIS_HOSTS value: "local:Host:port[:db[:password]]".
	redisHosts := fmt.Sprintf("local:%s:%d", redisHost, redisPort)
	switch {
	case password != "" && username != "":
		redisHosts = fmt.Sprintf("local:%s:%d:0:%s", redisHost, redisPort, password)
	case password != "":
		redisHosts = fmt.Sprintf("local:%s:%d:0:%s", redisHost, redisPort, password)
	}

	envVars := []corev1.EnvVar{
		{Name: "REDIS_HOSTS", Value: redisHosts},
		{Name: "URL_PREFIX", Value: routePrefix},
		{Name: "TRUST_PROXY", Value: "true"},
		// Disable Commander's own basic auth – gateway handles auth
		{Name: "HTTP_USER", Value: ""},
		{Name: "HTTP_PASSWORD", Value: ""},
	}
	if username != "" {
		envVars = append(envVars, corev1.EnvVar{Name: "REDIS_USERNAME", Value: username})
	}

	desired := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: inst.Deployment, Namespace: inst.Namespace, Labels: labels},
		Spec: appsv1.DeploymentSpec{
			Replicas: &replicas,
			Selector: &metav1.LabelSelector{MatchLabels: labels},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: labels},
				Spec: corev1.PodSpec{
					InitContainers: []corev1.Container{{
						Name:            "copy-redis-commander-config",
						Image:           h.cfg.Image,
						ImagePullPolicy: console.ParseImagePullPolicy(h.cfg.ImagePullPolicy),
						Command:         []string{"/bin/sh", "-ec"},
						Args:            []string{"cp -R /redis-commander/config/. /work/config/"},
						VolumeMounts: []corev1.VolumeMount{{
							Name:      "redis-commander-config",
							MountPath: "/work/config",
						}},
					}},
					Containers: []corev1.Container{{
						Name:            "redis-commander",
						Image:           h.cfg.Image,
						ImagePullPolicy: console.ParseImagePullPolicy(h.cfg.ImagePullPolicy),
						Ports: []corev1.ContainerPort{{
							Name: "http", ContainerPort: redisCommanderTargetPort, Protocol: corev1.ProtocolTCP,
						}},
						Resources: corev1.ResourceRequirements{
							Requests: corev1.ResourceList{
								corev1.ResourceCPU:    resource.MustParse("50m"),
								corev1.ResourceMemory: resource.MustParse("64Mi"),
							},
							Limits: corev1.ResourceList{
								corev1.ResourceCPU:    resource.MustParse("200m"),
								corev1.ResourceMemory: resource.MustParse("128Mi"),
							},
						},
						Env: envVars,
						VolumeMounts: []corev1.VolumeMount{{
							Name:      "redis-commander-config",
							MountPath: "/redis-commander/config",
						}},
						ReadinessProbe: &corev1.Probe{
							ProbeHandler: corev1.ProbeHandler{
								HTTPGet: &corev1.HTTPGetAction{Path: routePrefix + "/", Port: intstr.FromInt32(redisCommanderTargetPort)},
							},
							InitialDelaySeconds: 5, PeriodSeconds: 5, TimeoutSeconds: 2, FailureThreshold: 12,
						},
					}},
					Volumes: []corev1.Volume{
						{
							Name: "redis-commander-config",
							VolumeSource: corev1.VolumeSource{
								EmptyDir: &corev1.EmptyDirVolumeSource{},
							},
						},
					},
					Tolerations: []corev1.Toleration{
						{
							Key:      "pool",
							Operator: corev1.TolerationOpExists,
							Effect:   corev1.TaintEffectNoSchedule,
						},
					},
				},
			},
		},
	}

	if _, err := h.K8s.AppsV1().Deployments(inst.Namespace).Create(rCtx, desired, metav1.CreateOptions{}); err != nil {
		if !apierrors.IsAlreadyExists(err) {
			return err
		}
		existing, getErr := h.K8s.AppsV1().Deployments(inst.Namespace).Get(rCtx, inst.Deployment, metav1.GetOptions{})
		if getErr != nil {
			return getErr
		}
		existing.Labels = labels
		existing.Spec = desired.Spec
		if _, updateErr := h.K8s.AppsV1().Deployments(inst.Namespace).Update(rCtx, existing, metav1.UpdateOptions{}); updateErr != nil {
			return updateErr
		}
	}

	svc := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Name: inst.Service, Namespace: inst.Namespace, Labels: labels},
		Spec: corev1.ServiceSpec{
			Type: corev1.ServiceTypeClusterIP, Selector: labels,
			Ports: []corev1.ServicePort{{
				Name: "http", Port: redisCommanderServicePort, TargetPort: intstr.FromInt32(redisCommanderTargetPort), Protocol: corev1.ProtocolTCP,
			}},
		},
	}
	if _, err := h.K8s.CoreV1().Services(inst.Namespace).Create(rCtx, svc, metav1.CreateOptions{}); err != nil {
		if !apierrors.IsAlreadyExists(err) {
			return err
		}
	}

	h.Logger.Info("ensured redis console instance", zap.String("environment", inst.Environment))
	return nil
}

func (h *Handler) cleanupInactive(ctx context.Context) {
	now := time.Now().UTC()
	h.InstanceMu.Lock()
	defer h.InstanceMu.Unlock()
	for env, inst := range h.Instances {
		if inst == nil {
			delete(h.Instances, env)
			continue
		}
		if now.Sub(inst.LastAccess) < h.IdleTimeout || h.HasActiveSession(env, sessionPrefix, now) {
			continue
		}
		cleanCtx, cancel := context.WithTimeout(ctx, h.TerminationTimeout)
		if err := h.DeleteInstance(cleanCtx, inst.Namespace, inst.Deployment, inst.Service); err != nil {
			cancel()
			h.Logger.Warn("failed to cleanup redis console instance", zap.String("environment", env), zap.Error(err))
			continue
		}
		cancel()
		delete(h.Instances, env)
		h.Logger.Info("cleaned up idle redis console instance", zap.String("environment", env))
	}
	h.CleanupExpiredSessions(sessionPrefix, now)
}

// ---- helpers ------------------------------------------------------------------

func (h *Handler) resolveRedisService(envName string) (environment.Service, error) {
	if h.listServices == nil {
		return environment.Service{}, errNoRedisService
	}
	services := h.listServices(envName)
	matching := make([]environment.Service, 0)
	for _, svc := range services {
		if svc.Kind == environment.ServiceKindRedis {
			matching = append(matching, svc)
		}
	}
	if len(matching) == 0 {
		h.Logger.Warn("no redis service found for environment",
			zap.String("environment", envName),
			zap.Int("total_services", len(services)),
			zap.Strings("kinds", environment.ServiceKinds(services)),
		)
		return environment.Service{}, errNoRedisService
	}
	sort.Slice(matching, func(i, j int) bool {
		if matching[i].Namespace == matching[j].Namespace {
			return matching[i].Name < matching[j].Name
		}
		return matching[i].Namespace < matching[j].Namespace
	})
	return matching[0], nil
}

func (h *Handler) resolveSecretName(envName, svcNamespace string) (string, error) {
	if name := strings.TrimSpace(h.cfg.SecretName); name != "" {
		return name, nil
	}
	if h.nameTemplate == nil {
		return "", errNoSecretName
	}
	var rendered strings.Builder
	if err := h.nameTemplate.Execute(&rendered, map[string]any{
		"Environment": envName, "Namespace": svcNamespace, "Env": envName,
	}); err != nil {
		return "", fmt.Errorf("render secret name template: %w", err)
	}
	name := strings.TrimSpace(rendered.String())
	if name == "" {
		return "", errNoSecretName
	}
	return name, nil
}

func (h *Handler) hasCredentialConfig() bool {
	return strings.TrimSpace(h.cfg.SecretName) != "" || h.nameTemplate != nil
}

func (h *Handler) resolveCredentialsNamespace(svcNamespace string) string {
	if sn := strings.TrimSpace(h.cfg.SecretNamespace); sn != "" {
		return sn
	}
	if svcNamespace != "" {
		return svcNamespace
	}
	return "default"
}

func (h *Handler) getCredentials(ctx context.Context, envName, namespace, secretName string) (password, username string, err error) {
	if h.getSecret != nil {
		secret, e := h.getSecret(namespace, secretName)
		if e != nil {
			return "", "", e
		}
		pw, _ := console.SecretStringValue(secret, h.cfg.SecretPasswordKey)
		un, _ := console.SecretStringValue(secret, h.cfg.SecretUsernameKey)
		return pw, un, nil
	}
	if h.secretBroker != nil {
		credentials, e := h.secretBroker.GetCredentials(ctx, secretbroker.CredentialsRequest{
			Tool:        secretbroker.ToolRedis,
			Environment: envName,
			Namespace:   namespace,
			Name:        secretName,
			UsernameKey: h.cfg.SecretUsernameKey,
			PasswordKey: h.cfg.SecretPasswordKey,
		})
		if e != nil {
			return "", "", e
		}
		return credentials.Password, credentials.Username, nil
	}
	if h.getSecret == nil {
		return "", "", errNoCredentials
	}
	return "", "", errNoCredentials
}

func (h *Handler) storeSession(ctx context.Context, token string, s session) error {
	payload, err := json.Marshal(s)
	if err != nil {
		return err
	}
	return h.SessionStore.Set(ctx, console.SessionKey(sessionPrefix, token), payload, time.Until(s.ExpiresAt))
}

func (h *Handler) getSession(token string) (session, bool) {
	payload, err := h.SessionStore.Get(context.Background(), console.SessionKey(sessionPrefix, token))
	if errors.Is(err, sessionstore.ErrNotFound) {
		return session{}, false
	}
	if err != nil {
		return session{}, false
	}
	var s session
	if err := json.Unmarshal(payload, &s); err != nil {
		_ = h.SessionStore.Delete(context.Background(), console.SessionKey(sessionPrefix, token))
		return session{}, false
	}
	if time.Now().After(s.ExpiresAt) {
		_ = h.SessionStore.Delete(context.Background(), console.SessionKey(sessionPrefix, token))
		return session{}, false
	}
	return s, true
}

func (h *Handler) touchSession(token string) {
	s, ok := h.getSession(token)
	if !ok {
		return
	}
	s.LastAccess = time.Now().UTC()
	s.ExpiresAt = s.LastAccess.Add(h.SessionTTL)
	_ = h.storeSession(context.Background(), token, s)
}

func instanceName(envName string) string {
	return "admin-gateway-redis-commander-" + console.SanitizeDNSLabel(envName)
}

func instanceLabels(envName string) map[string]string {
	safe := console.SanitizeDNSLabel(envName)
	return map[string]string{
		"app.kubernetes.io/name":       "admin-gateway-redis-commander",
		"app.kubernetes.io/instance":   safe,
		"app.kubernetes.io/part-of":    "admin-gateway",
		"admin-gateway.io/environment": safe,
		"admin-gateway.io/component":   "redis-console",
	}
}

func nonNilSessionStore(store sessionstore.Store) sessionstore.Store {
	if store != nil {
		return store
	}
	return sessionstore.NewMemoryStore()
}

const sessionPrefix = "redis:"

var (
	errNoRedisService = fmt.Errorf("no redis service for environment")
	errNoEnvironment  = fmt.Errorf("environment not found")
	errNoSecretName   = fmt.Errorf("redis credentials secret name is not configured")
	errNoCredentials  = fmt.Errorf("redis credentials not found")
)
