package mongoexpress

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"path"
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
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	kubernetes "k8s.io/client-go/kubernetes"
)

const (
	mongoExpressServicePort int32 = 80
	mongoExpressTargetPort  int32 = 8081
	mongoSessionCookie            = "mongo_token"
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
	cfg              config.MongoConsoleConfig
	listServices     listServicesFunc
	listEnvironments environmentExistsFunc
	getSecret        getSecretFunc
	secretBroker     *secretbroker.Broker
	nameTemplate     *template.Template
	proxyTransport   http.RoundTripper
}

type LaunchResponse struct {
	URL         string `json:"url"`
	Environment string `json:"environment"`
	Server      string `json:"server"`
	ExpiresAt   string `json:"expiresAt"`
}

type Config struct {
	ConsoleConfig     config.MongoConsoleConfig
	ListServices      listServicesFunc
	EnvironmentExists environmentExistsFunc
	GetSecret         getSecretFunc
	SecretBroker      *secretbroker.Broker
	SessionStore      sessionstore.Store
	Kubernetes        kubernetes.Interface
	Logger            *zap.Logger
}

func New(cfg Config) (*Handler, error) {
	sessionTTL := 10 * time.Minute
	if cfg.ConsoleConfig.SessionTTL != "" {
		parsed, err := time.ParseDuration(cfg.ConsoleConfig.SessionTTL)
		if err != nil {
			return nil, fmt.Errorf("invalid mongo_console.session_ttl: %w", err)
		}
		if parsed <= 0 {
			return nil, fmt.Errorf("mongo_console.session_ttl must be positive")
		}
		sessionTTL = parsed
	}

	idleTimeout := 15 * time.Minute
	if cfg.ConsoleConfig.IdleTimeout != "" {
		parsed, err := time.ParseDuration(cfg.ConsoleConfig.IdleTimeout)
		if err != nil {
			return nil, fmt.Errorf("invalid mongo_console.idle_timeout: %w", err)
		}
		if parsed <= 0 {
			return nil, fmt.Errorf("mongo_console.idle_timeout must be positive")
		}
		idleTimeout = parsed
	}

	cleanupInterval := 30 * time.Second
	if cfg.ConsoleConfig.CleanupInterval != "" {
		parsed, err := time.ParseDuration(cfg.ConsoleConfig.CleanupInterval)
		if err != nil {
			return nil, fmt.Errorf("invalid mongo_console.cleanup_interval: %w", err)
		}
		if parsed <= 0 {
			return nil, fmt.Errorf("mongo_console.cleanup_interval must be positive")
		}
		cleanupInterval = parsed
	}

	readinessTimeout := 60 * time.Second
	if cfg.ConsoleConfig.ReadinessTimeout != "" {
		parsed, err := time.ParseDuration(cfg.ConsoleConfig.ReadinessTimeout)
		if err != nil {
			return nil, fmt.Errorf("invalid mongo_console.readiness_timeout: %w", err)
		}
		if parsed <= 0 {
			return nil, fmt.Errorf("mongo_console.readiness_timeout must be positive")
		}
		readinessTimeout = parsed
	}

	if cfg.Kubernetes == nil {
		return nil, fmt.Errorf("mongo console requires kubernetes client")
	}

	logger := cfg.Logger
	if logger == nil {
		logger = zap.NewNop()
	}

	var nameTemplate *template.Template
	if strings.TrimSpace(cfg.ConsoleConfig.SecretNameTemplate) != "" {
		tmpl, err := template.New("mongo_secret_name").Parse(cfg.ConsoleConfig.SecretNameTemplate)
		if err != nil {
			return nil, fmt.Errorf("invalid mongo_console.secret_name_template: %w", err)
		}
		nameTemplate = tmpl
	}
	if cfg.ConsoleConfig.Enabled &&
		strings.TrimSpace(cfg.ConsoleConfig.SecretName) == "" &&
		strings.TrimSpace(cfg.ConsoleConfig.SecretNameTemplate) == "" {
		logger.Warn("mongo_console: no secret_name or secret_name_template configured; Open MongoDB will return 424 for all environments")
	}

	return &Handler{
		cfg:              cfg.ConsoleConfig,
		listServices:     cfg.ListServices,
		listEnvironments: cfg.EnvironmentExists,
		getSecret:        cfg.GetSecret,
		secretBroker:     cfg.SecretBroker,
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
			SessionPrefix:       mongoSessionPrefix,
			ReadyErrorPrefix:    "mongo console",
			LogReadyDiagnostics: true,
		},
		proxyTransport: http.DefaultTransport,
		nameTemplate:   nameTemplate,
	}, nil
}

func (h *Handler) proxyTransportOrDefault() http.RoundTripper {
	if h.proxyTransport != nil {
		return h.proxyTransport
	}
	return http.DefaultTransport
}

func (h *Handler) Start(ctx context.Context) {
	h.SpawnedBase.Start(ctx, h.cleanupInactive)
}

func (h *Handler) CreateLaunchHandler(w http.ResponseWriter, r *http.Request, environmentName string) {
	logger := logging.FromRequest(r, h.Logger)
	if !h.cfg.Enabled {
		console.ErrorResponse(w, http.StatusServiceUnavailable, "mongo console is disabled")
		return
	}

	environmentName = strings.TrimSpace(environmentName)
	if environmentName == "" {
		console.ErrorResponse(w, http.StatusBadRequest, "environment is required")
		return
	}

	instance, err := h.ensureInstance(r.Context(), environmentName, false)
	if err != nil {
		logger.Warn("mongo console launch failed", zap.Error(err), zap.String("environment", environmentName))
		switch err {
		case errNoEnvironment:
			console.ErrorResponse(w, http.StatusNotFound, err.Error())
		case errNoMongoService:
			console.ErrorResponse(w, http.StatusNotFound, err.Error())
		case errNoCredentials, errNoSecretName:
			mongoCredentialsErrorResponse(w)
		default:
			logger.Error("mongo console instance failed",
				zap.Error(err),
				zap.String("environment", environmentName),
			)
			console.ErrorResponse(w, http.StatusServiceUnavailable, "mongo console is unavailable")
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
		Host:        instance.Host,
		Port:        instance.Port,
		ExpiresAt:   now.Add(h.SessionTTL),
		LastAccess:  now,
	}); err != nil {
		logger.Warn("failed to store mongo console session", zap.Error(err), zap.String("environment", environmentName))
		console.ErrorResponse(w, http.StatusInternalServerError, "failed to create console session")
		return
	}

	response := LaunchResponse{
		URL:         mongoConsoleProxyBasePath(environmentName) + "?token=" + url.QueryEscape(token),
		Environment: environmentName,
		Server:      instance.Host,
		ExpiresAt:   now.Add(h.SessionTTL).Format(time.RFC3339),
	}

	logger.Info("created mongo console launch session", zap.String("environment", environmentName), zap.String("instance", instance.Deployment))

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	if err := json.NewEncoder(w).Encode(response); err != nil {
		console.ErrorResponse(w, http.StatusInternalServerError, "failed to encode response")
	}
}

func mongoCredentialsErrorResponse(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusFailedDependency)
	_ = json.NewEncoder(w).Encode(map[string]string{
		"error": "mongodb credentials not available",
		"hint":  "configure mongo_console.secret_name or mongo_console.secret_name_template in gateway config",
	})
}

func (h *Handler) ProxyHandler(w http.ResponseWriter, r *http.Request, environmentName string) {
	logger := logging.FromRequest(r, h.Logger)
	if !h.cfg.Enabled {
		console.ErrorResponse(w, http.StatusServiceUnavailable, "mongo console is disabled")
		return
	}

	canonicalRoutePrefix := "/api/admin/mongodb/console/" + url.PathEscape(environmentName) + "/proxy"
	routePrefix := canonicalRoutePrefix
	legacyRoutePrefix := "/proxy/mongodb/" + url.PathEscape(environmentName)
	if strings.HasPrefix(r.URL.Path, legacyRoutePrefix) {
		routePrefix = legacyRoutePrefix
	}
	if r.URL.Path == routePrefix {
		redirect := *r.URL
		redirect.Path = routePrefix + "/"
		http.Redirect(w, r, redirect.String(), http.StatusTemporaryRedirect)
		return
	}

	queryToken := strings.TrimSpace(r.URL.Query().Get("token"))
	token := queryToken
	if token == "" {
		if cookie, cookieErr := r.Cookie(mongoSessionCookie); cookieErr == nil {
			token = strings.TrimSpace(cookie.Value)
		}
	}
	var instance *console.Instance
	var err error
	if token == "" {
		var ok bool
		instance, ok = h.GetInstance(environmentName)
		if !ok {
			console.ErrorResponse(w, http.StatusBadRequest, "token is required")
			return
		}
	} else {
		storedSession, ok := h.getSession(token)
		if !ok {
			console.ErrorResponse(w, http.StatusUnauthorized, "invalid or expired token")
			return
		}
		if storedSession.Environment != environmentName {
			console.ErrorResponse(w, http.StatusForbidden, "token environment mismatch")
			return
		}

		instance, err = h.ensureInstance(r.Context(), environmentName, true)
		if err != nil {
			logger.Warn("mongo console proxy bootstrap failed", zap.Error(err), zap.String("environment", environmentName))
			console.ErrorResponse(w, http.StatusServiceUnavailable, "mongo console is unavailable")
			return
		}
		h.touchSession(token)
		if queryToken != "" {
			setMongoSessionCookie(w, routePrefix, token, h.SessionTTL)
			clean := *r.URL
			clean.Path = routePrefix + "/"
			query := clean.Query()
			query.Del("token")
			clean.RawQuery = query.Encode()
			http.Redirect(w, r, clean.String(), http.StatusTemporaryRedirect)
			return
		}
	}

	h.TouchInstance(environmentName, time.Now().UTC())

	target := &url.URL{
		Scheme: "http",
		Host:   net.JoinHostPort(instance.Host, strconv.Itoa(int(instance.Port))),
		Path:   "/",
	}

	proxy := &httputil.ReverseProxy{
		Transport: h.proxyTransportOrDefault(),
		Director: func(req *http.Request) {
			req.URL.Scheme = target.Scheme
			req.URL.Host = target.Host
			req.Host = target.Host

			req.URL.Path = normalizeMongoExpressUpstreamPath(req.URL.Path, canonicalRoutePrefix, legacyRoutePrefix)
			req.URL.RawPath = ""
			req.RequestURI = ""
			req.Header.Set("Accept-Encoding", "identity")

			query := req.URL.Query()
			if queryToken != "" {
				query.Del("token")
			}
			req.URL.RawQuery = query.Encode()

			console.SetForwardHeaders(req, r.RemoteAddr)
		},
		FlushInterval: 250 * time.Millisecond,
		ErrorHandler: func(writer http.ResponseWriter, request *http.Request, err error) {
			requestLogger := logging.FromRequest(request, h.Logger).With(zap.String("environment", environmentName))
			requestLogger.Warn("mongo console proxy error", zap.Error(err))
			console.ErrorResponse(writer, http.StatusBadGateway, "mongo console proxy request failed")
		},
		ModifyResponse: func(response *http.Response) error {
			if location := response.Header.Get("Location"); location != "" {
				response.Header.Set("Location", rewriteMongoExpressLocation(location, canonicalRoutePrefix, legacyRoutePrefix))
			}
			response.Header.Del("Content-Security-Policy")
			response.Header.Del("Content-Security-Policy-Report-Only")
			response.Header.Del("X-Frame-Options")

			return nil
		},
	}

	proxy.ServeHTTP(w, r)
}

func normalizeMongoExpressUpstreamPath(requestPath, routePrefix, legacyRoutePrefix string) string {
	normalizedPath := path.Clean("/" + strings.TrimLeft(requestPath, "/"))
	routePrefix = strings.TrimRight(routePrefix, "/")
	legacyRoutePrefix = strings.TrimRight(legacyRoutePrefix, "/")

	if normalizedPath == routePrefix {
		return routePrefix + "/"
	}
	if strings.HasPrefix(normalizedPath, routePrefix+"/") {
		return normalizedPath
	}

	if legacyRoutePrefix != "" {
		if normalizedPath == legacyRoutePrefix {
			return routePrefix + "/"
		}
		if strings.HasPrefix(normalizedPath, legacyRoutePrefix+"/") {
			return routePrefix + "/" + strings.TrimPrefix(normalizedPath, legacyRoutePrefix+"/")
		}
	}

	if normalizedPath == "/" {
		return routePrefix + "/"
	}
	return routePrefix + "/" + strings.TrimLeft(normalizedPath, "/")
}

func rewriteMongoExpressLocation(location, routePrefix, legacyRoutePrefix string) string {
	routePrefix = strings.TrimRight(routePrefix, "/")
	legacyRoutePrefix = strings.TrimRight(legacyRoutePrefix, "/")
	if location == "" || routePrefix == "" {
		return location
	}
	if strings.HasPrefix(location, routePrefix+"/") || location == routePrefix {
		return location
	}
	if legacyRoutePrefix != "" && (strings.HasPrefix(location, legacyRoutePrefix+"/") || location == legacyRoutePrefix) {
		return routePrefix + strings.TrimPrefix(location, legacyRoutePrefix)
	}
	if strings.HasPrefix(location, "/") && !strings.HasPrefix(location, "//") {
		if location == "/" {
			return routePrefix + "/"
		}
		return routePrefix + "/" + strings.TrimLeft(location, "/")
	}
	return location
}

func setMongoSessionCookie(w http.ResponseWriter, pathPrefix, token string, ttl time.Duration) {
	http.SetCookie(w, &http.Cookie{
		Name:     mongoSessionCookie,
		Value:    token,
		Path:     pathPrefix,
		MaxAge:   int(ttl.Seconds()),
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteLaxMode,
	})
}

func (h *Handler) ensureInstance(ctx context.Context, environmentName string, waitForReady bool) (*console.Instance, error) {
	if h.cfg == (config.MongoConsoleConfig{}) {
		return nil, errNoConfiguration
	}
	if !h.validateEnvironment(environmentName) {
		return nil, errNoEnvironment
	}
	if strings.TrimSpace(h.cfg.SecretUserKey) == "" {
		return nil, errMissingSecretUserKey
	}
	if strings.TrimSpace(h.cfg.SecretPasswordKey) == "" {
		return nil, errMissingSecretPasswordKey
	}

	h.InstanceMu.Lock()
	if current, ok := h.Instances[environmentName]; ok {
		current.LastAccess = time.Now().UTC()
		h.InstanceMu.Unlock()
		if !waitForReady {
			return current, nil
		}
		if err := h.WaitForReady(ctx, current.Namespace, current.Deployment); err != nil {
			return nil, err
		}
		return current, nil
	}
	h.InstanceMu.Unlock()

	mongoSvc, err := h.resolveMongoService(environmentName)
	if err != nil {
		return nil, err
	}

	mongoHost := strings.TrimSpace(mongoSvc.Name)
	mongoNamespace := strings.TrimSpace(mongoSvc.Namespace)
	if mongoHost == "" || mongoNamespace == "" {
		return nil, errNoMongoService
	}

	secretName, err := h.resolveSecretName(environmentName, mongoNamespace)
	if err != nil {
		return nil, err
	}

	username, password, database, err := h.getCredentials(ctx, environmentName, h.resolveCredentialsNamespace(mongoNamespace), secretName)
	if err != nil {
		return nil, errNoCredentials
	}

	instanceName := mongoExpressInstanceName(environmentName)
	serviceName := mongoExpressServiceName(environmentName)
	spawnNamespace := strings.TrimSpace(h.cfg.PodNamespace)
	if spawnNamespace == "" {
		spawnNamespace = mongoNamespace
	}

	created := &console.Instance{
		Environment: environmentName,
		Namespace:   spawnNamespace,
		Deployment:  instanceName,
		Service:     serviceName,
		Host:        serviceName + "." + spawnNamespace + ".svc.cluster.local",
		Port:        mongoExpressServicePort,
		LastAccess:  time.Now().UTC(),
	}

	if err := h.ensureInstanceResources(ctx, created, mongoHost+"."+mongoNamespace+".svc.cluster.local", username, password, database); err != nil {
		return nil, err
	}

	h.InstanceMu.Lock()
	if existing, ok := h.Instances[environmentName]; ok {
		existing.LastAccess = time.Now().UTC()
		h.InstanceMu.Unlock()
		if !waitForReady {
			return existing, nil
		}
		if err := h.WaitForReady(ctx, existing.Namespace, existing.Deployment); err != nil {
			return nil, err
		}
		return existing, nil
	}

	h.Instances[environmentName] = created
	h.InstanceMu.Unlock()

	if !waitForReady {
		return created, nil
	}
	if err := h.WaitForReady(ctx, created.Namespace, created.Deployment); err != nil {
		return nil, err
	}

	return created, nil
}

func (h *Handler) ensureInstanceResources(ctx context.Context, instance *console.Instance, mongoHost, username, password, database string) error {
	resourceCtx, cancel := context.WithTimeout(ctx, h.ReadinessTimeout)
	defer cancel()

	labels := instanceLabels(instance.Environment)
	replicas := int32(1)
	mongoPort := strconv.FormatInt(int64(h.cfg.MongoPort), 10)
	authDatabase := console.NonEmptyOrDefault(database, "admin")
	mongoURL := mongodbConnectionURL(mongoHost, mongoPort, username, password, authDatabase)
	siteBaseURL := mongoConsoleProxyBasePath(instance.Environment)

	desiredDeployment := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{
			Name:      instance.Deployment,
			Namespace: instance.Namespace,
			Labels:    labels,
		},
		Spec: appsv1.DeploymentSpec{
			Replicas: &replicas,
			Selector: &metav1.LabelSelector{MatchLabels: labels},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{
					Labels: labels,
				},
				Spec: corev1.PodSpec{
					SecurityContext: &corev1.PodSecurityContext{
						RunAsNonRoot: console.BoolPtr(true),
						RunAsUser:    console.Int64Ptr(999),
						RunAsGroup:   console.Int64Ptr(999),
						FSGroup:      console.Int64Ptr(999),
					},
					Containers: []corev1.Container{
						{
							Name:            "mongo-express",
							Image:           h.cfg.Image,
							ImagePullPolicy: console.ParseImagePullPolicy(h.cfg.ImagePullPolicy),
							Ports: []corev1.ContainerPort{{
								Name:          "http",
								ContainerPort: mongoExpressTargetPort,
								Protocol:      corev1.ProtocolTCP,
							}},
							Env: []corev1.EnvVar{
								{Name: "ME_CONFIG_BASICAUTH", Value: "false"},
								{Name: "ME_CONFIG_BASICAUTH_ENABLED", Value: "false"},
								{Name: "ME_CONFIG_BASICAUTH_USERNAME", Value: ""},
								{Name: "ME_CONFIG_BASICAUTH_PASSWORD", Value: ""},
								{Name: "ME_CONFIG_SITE_BASEURL", Value: siteBaseURL},
								{Name: "ME_CONFIG_MONGODB_ENABLE_ADMIN", Value: "true"},
								{Name: "ME_CONFIG_OPTIONS_EDITORTHEME", Value: "pe-dark"},
								{Name: "ME_CONFIG_MONGODB_URL", Value: mongoURL},
								{Name: "ME_CONFIG_MONGODB_SERVER", Value: mongoHost},
								{Name: "ME_CONFIG_MONGODB_PORT", Value: mongoPort},
								{Name: "ME_CONFIG_MONGODB_AUTH_DATABASE", Value: authDatabase},
								{Name: "ME_CONFIG_MONGODB_ADMINUSERNAME", Value: username},
								{Name: "ME_CONFIG_MONGODB_ADMINPASSWORD", Value: password},
							},
							ReadinessProbe: &corev1.Probe{
								ProbeHandler: corev1.ProbeHandler{
									HTTPGet: &corev1.HTTPGetAction{
										Path: siteBaseURL,
										Port: intstr.FromInt32(mongoExpressTargetPort),
									},
								},
								InitialDelaySeconds: 5,
								PeriodSeconds:       5,
								TimeoutSeconds:      2,
								FailureThreshold:    12,
							},
							LivenessProbe: &corev1.Probe{
								ProbeHandler: corev1.ProbeHandler{
									HTTPGet: &corev1.HTTPGetAction{
										Path: siteBaseURL,
										Port: intstr.FromInt32(mongoExpressTargetPort),
									},
								},
								InitialDelaySeconds: 10,
								PeriodSeconds:       10,
								TimeoutSeconds:      2,
								FailureThreshold:    6,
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

	if _, err := h.K8s.AppsV1().Deployments(instance.Namespace).Create(resourceCtx, desiredDeployment, metav1.CreateOptions{}); err != nil {
		if !apierrors.IsAlreadyExists(err) {
			return err
		}
		existing, getErr := h.K8s.AppsV1().Deployments(instance.Namespace).Get(resourceCtx, instance.Deployment, metav1.GetOptions{})
		if getErr != nil {
			return getErr
		}
		existing.Labels = labels
		existing.Spec = desiredDeployment.Spec
		if _, updateErr := h.K8s.AppsV1().Deployments(instance.Namespace).Update(resourceCtx, existing, metav1.UpdateOptions{}); updateErr != nil {
			return updateErr
		}
	}

	desiredService := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{
			Name:      instance.Service,
			Namespace: instance.Namespace,
			Labels:    labels,
		},
		Spec: corev1.ServiceSpec{
			Type:     corev1.ServiceTypeClusterIP,
			Selector: labels,
			Ports: []corev1.ServicePort{{
				Name:       "http",
				Port:       mongoExpressServicePort,
				TargetPort: intstr.FromInt32(mongoExpressTargetPort),
				Protocol:   corev1.ProtocolTCP,
			}},
		},
	}

	if _, err := h.K8s.CoreV1().Services(instance.Namespace).Create(resourceCtx, desiredService, metav1.CreateOptions{}); err != nil {
		if !apierrors.IsAlreadyExists(err) {
			return err
		}
	}

	h.Logger.Info(
		"ensured mongo console instance",
		zap.String("environment", instance.Environment),
		zap.String("deployment", instance.Deployment),
		zap.String("service", instance.Service),
	)
	return nil
}

func mongoConsoleProxyBasePath(environmentName string) string {
	return "/api/admin/mongodb/console/" + url.PathEscape(environmentName) + "/proxy/"
}

func mongodbConnectionURL(host, port, username, password, authDatabase string) string {
	userInfo := url.UserPassword(username, password)
	query := url.Values{}
	if authDatabase != "" {
		query.Set("authSource", authDatabase)
	}
	u := url.URL{
		Scheme:   "mongodb",
		User:     userInfo,
		Host:     net.JoinHostPort(host, port),
		Path:     "/" + strings.TrimLeft(authDatabase, "/"),
		RawQuery: query.Encode(),
	}
	return u.String()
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

		if now.Sub(inst.LastAccess) < h.IdleTimeout {
			continue
		}

		if h.HasActiveSession(env, mongoSessionPrefix, now) {
			continue
		}

		cleanupCtx, cancel := context.WithTimeout(ctx, h.TerminationTimeout)
		if err := h.DeleteInstance(cleanupCtx, inst.Namespace, inst.Deployment, inst.Service); err != nil {
			cancel()
			h.Logger.Warn("failed to cleanup inactive mongo console instance", zap.String("environment", env), zap.Error(err))
			continue
		}
		cancel()

		delete(h.Instances, env)
		h.Logger.Info("cleaned up inactive mongo console instance", zap.String("environment", env), zap.Int64("idle_seconds", int64(now.Sub(inst.LastAccess).Seconds())))
	}

	h.CleanupExpiredSessions(mongoSessionPrefix, now)
}

func (h *Handler) resolveMongoService(environmentName string) (environment.Service, error) {
	if h.listServices == nil {
		return environment.Service{}, errNoMongoService
	}

	services := h.listServices(environmentName)
	for _, service := range services {
		if service.Kind == environment.ServiceKindMongoDB {
			return service, nil
		}
	}

	return environment.Service{}, errNoMongoService
}

func (h *Handler) resolveSecretName(environmentName, mongoNamespace string) (string, error) {
	if trimmed := strings.TrimSpace(h.cfg.SecretName); trimmed != "" {
		return trimmed, nil
	}

	if h.nameTemplate == nil {
		return "", errNoSecretName
	}

	var rendered strings.Builder
	if err := h.nameTemplate.Execute(&rendered, map[string]any{
		"Environment": environmentName,
		"Namespace":   mongoNamespace,
		"Env":         environmentName,
	}); err != nil {
		return "", fmt.Errorf("render secret name template: %w", err)
	}

	name := strings.TrimSpace(rendered.String())
	if name == "" {
		return "", errNoSecretName
	}
	return name, nil
}

func (h *Handler) resolveCredentialsNamespace(mongoNamespace string) string {
	// secret_namespace takes priority: allows reading credentials from a different namespace
	// (e.g. flux-system) than the MongoDB workload namespace.
	if sn := strings.TrimSpace(h.cfg.SecretNamespace); sn != "" {
		return sn
	}
	if mongoNamespace != "" {
		return mongoNamespace
	}
	return "default"
}

func (h *Handler) getCredentials(ctx context.Context, environmentName, namespace, secretName string) (string, string, string, error) {
	if h.secretBroker != nil {
		credentials, err := h.secretBroker.GetCredentials(ctx, secretbroker.CredentialsRequest{
			Tool:            secretbroker.ToolMongoDB,
			Environment:     environmentName,
			Namespace:       namespace,
			Name:            secretName,
			UsernameKey:     h.cfg.SecretUserKey,
			PasswordKey:     h.cfg.SecretPasswordKey,
			DatabaseKey:     h.cfg.SecretDatabaseKey,
			DefaultUsername: h.cfg.DefaultUsername,
		})
		if err != nil {
			return "", "", "", err
		}
		database := console.NonEmptyOrDefault(h.cfg.MongoDatabase, "admin")
		if credentials.Database != "" {
			database = credentials.Database
		}
		return credentials.Username, credentials.Password, database, nil
	}

	if h.getSecret == nil {
		return "", "", "", errNoCredentials
	}
	secret, err := h.getSecret(namespace, secretName)
	if err != nil {
		return "", "", "", err
	}

	user, ok := console.SecretStringValue(secret, h.cfg.SecretUserKey)
	if !ok || strings.TrimSpace(user) == "" {
		if def := strings.TrimSpace(h.cfg.DefaultUsername); def != "" {
			user = def
		} else {
			return "", "", "", errNoCredentials
		}
	}
	password, ok := console.SecretStringValue(secret, h.cfg.SecretPasswordKey)
	if !ok || strings.TrimSpace(password) == "" {
		return "", "", "", errNoCredentials
	}

	database := console.NonEmptyOrDefault(h.cfg.MongoDatabase, "admin")
	if h.cfg.SecretDatabaseKey != "" {
		if db, ok := console.SecretStringValue(secret, h.cfg.SecretDatabaseKey); ok && strings.TrimSpace(db) != "" {
			database = db
		}
	}

	return user, password, database, nil
}

func (h *Handler) validateEnvironment(environmentName string) bool {
	if h.listEnvironments == nil {
		return true
	}
	return h.listEnvironments(environmentName)
}

func (h *Handler) storeSession(ctx context.Context, token string, state session) error {
	payload, err := json.Marshal(state)
	if err != nil {
		return err
	}
	return h.SessionStore.Set(ctx, console.SessionKey(mongoSessionPrefix, token), payload, time.Until(state.ExpiresAt))
}

func (h *Handler) getSession(token string) (session, bool) {
	payload, err := h.SessionStore.Get(context.Background(), console.SessionKey(mongoSessionPrefix, token))
	if errors.Is(err, sessionstore.ErrNotFound) {
		return session{}, false
	}
	if err != nil {
		h.Logger.Warn("failed to read mongo console session", zap.Error(err))
		return session{}, false
	}

	var stored session
	if err := json.Unmarshal(payload, &stored); err != nil {
		h.Logger.Warn("failed to decode mongo console session", zap.Error(err))
		_ = h.SessionStore.Delete(context.Background(), console.SessionKey(mongoSessionPrefix, token))
		return session{}, false
	}
	if time.Now().After(stored.ExpiresAt) {
		_ = h.SessionStore.Delete(context.Background(), console.SessionKey(mongoSessionPrefix, token))
		return session{}, false
	}
	return stored, true
}

func (h *Handler) touchSession(token string) {
	value, ok := h.getSession(token)
	if !ok {
		return
	}
	value.LastAccess = time.Now().UTC()
	value.ExpiresAt = value.LastAccess.Add(h.SessionTTL)
	if err := h.storeSession(context.Background(), token, value); err != nil {
		h.Logger.Warn("failed to refresh mongo console session", zap.Error(err))
	}
}

func mongoExpressInstanceName(environmentName string) string {
	return "admin-gateway-mongo-express-" + console.SanitizeDNSLabel(environmentName)
}

func mongoExpressServiceName(environmentName string) string {
	return "admin-gateway-mongo-express-" + console.SanitizeDNSLabel(environmentName)
}

func instanceLabels(environmentName string) map[string]string {
	safeEnv := console.SanitizeDNSLabel(environmentName)
	return map[string]string{
		"app.kubernetes.io/name":       "admin-gateway-mongo-express",
		"app.kubernetes.io/instance":   safeEnv,
		"app.kubernetes.io/part-of":    "admin-gateway",
		"admin-gateway.io/environment": safeEnv,
		"admin-gateway.io/component":   "mongo-console",
	}
}

const mongoSessionPrefix = "mongo:"

func nonNilSessionStore(store sessionstore.Store) sessionstore.Store {
	if store != nil {
		return store
	}
	return sessionstore.NewMemoryStore()
}

var (
	errNoMongoService           = fmt.Errorf("no mongodb service for environment")
	errNoEnvironment            = fmt.Errorf("environment is not owned by platform")
	errNoSecretName             = fmt.Errorf("mongodb secret name is not configured")
	errNoConfiguration          = fmt.Errorf("mongo console config is empty")
	errNoCredentials            = fmt.Errorf("mongodb credentials not found in secret")
	errMissingSecretUserKey     = fmt.Errorf("mongo_console.secret_user_key must be set")
	errMissingSecretPasswordKey = fmt.Errorf("mongo_console.secret_password_key must be set")
)
