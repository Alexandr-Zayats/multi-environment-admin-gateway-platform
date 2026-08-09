package pgconsole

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
	pgwebServicePort int32 = 80
	pgwebTargetPort  int32 = 8081
)

const pgwebEnterFixScript = `;(() => {
  if (window.__adminGatewayPgwebEnterFixInstalled) return;
  window.__adminGatewayPgwebEnterFixInstalled = true;

  const triggerRun = (event) => {
    const target = event.target;
    const isEditable = target instanceof HTMLTextAreaElement || target.isContentEditable;
    if (!target || !isEditable) {
      return;
    }

    const isMac = navigator.platform.toLowerCase().includes('mac');
    const shortcut = isMac ? event.metaKey : event.ctrlKey;
    if (!(event.key === 'Enter' && shortcut)) {
      return;
    }

    const form = target.closest('form');
    if (!form) {
      return;
    }

    const action = (form.getAttribute('action') || '').toLowerCase();
    const isQueryPath = /query|sql/.test(window.location.pathname || '');
    const isQueryForm =
      action.includes('/api/query') ||
      action.includes('/query') ||
      /query|sql/i.test(form.id || '') ||
      /query|sql/i.test(form.className || '') ||
      isQueryPath;

    if (!isQueryForm) {
      return;
    }

    const runButton =
      form.querySelector('button[type="submit"][value="Run"]') ||
      form.querySelector('button[type="submit"]') ||
      Array.from(form.querySelectorAll('button')).find((button) => /run|execute/i.test(button.textContent || '')) ||
      form.querySelector('input[type="submit"]') ||
      form.querySelector('input[type="button"]');
    if (runButton instanceof HTMLElement) {
      event.preventDefault();
      runButton.click();
      return;
    }

    if (typeof form.requestSubmit === 'function') {
      event.preventDefault();
      form.requestSubmit();
    } else {
      event.preventDefault();
      form.submit();
    }
  };

  window.addEventListener('keydown', triggerRun, true);
})();`

const pgwebActivityFixScript = `;(() => {
  if (window.__adminGatewayPgwebActivityFixInstalled) return;
  window.__adminGatewayPgwebActivityFixInstalled = true;

  const actionOptions = {
    action: {
      name: "stop_query",
      title: "stop",
      data: "pid",
      style: "danger"
    }
  };

  const normalizeActivityData = (data) => {
    if (!data || typeof data !== "object") {
      return { error: "Failed to parse the JSON response." };
    }
    if (data.error) {
      return data;
    }

    const columns = Array.isArray(data.columns) ? data.columns.map((col) => String(col)) : [];
    const rows = Array.isArray(data.rows) ? data.rows.map((row) => {
      if (Array.isArray(row)) {
        return row.map((value) => value === undefined ? null : value);
      }
      if (row && typeof row === "object") {
        return columns.map((col) => Object.prototype.hasOwnProperty.call(row, col) ? row[col] : null);
      }
      return [row === undefined ? null : row];
    }) : [];

    return Object.assign({}, data, { columns, rows });
  };

  const parseJSON = (text) => {
    try {
      return JSON.parse(text);
    } catch (error) {
      const start = text.search(/[\{\[]/);
      if (start > 0) {
        return JSON.parse(text.slice(start));
      }
      throw error;
    }
  };

  window.showActivityPanel = function() {
    if (typeof setCurrentTab === "function") {
      setCurrentTab("table_activity");
    }
    if (window.jQuery) {
      jQuery("#input").hide();
      jQuery("#body").addClass("full");
    }

    const headers = {};
    if (typeof getSessionId === "function") {
      headers["x-session-id"] = getSessionId();
    }

    fetch("api/activity", {
      method: "GET",
      cache: "no-store",
      credentials: "same-origin",
      headers
    })
      .then((response) => response.text().then((text) => {
        if (!response.ok) {
          return { error: text || ("HTTP " + response.status) };
        }
        return normalizeActivityData(parseJSON(text));
      }))
      .then((data) => {
        if (typeof buildTable === "function") {
          buildTable(data, null, null, actionOptions);
        }
      })
      .catch((error) => {
        if (typeof buildTable === "function") {
          buildTable({ error: error && error.message ? error.message : "Failed to parse the JSON response.", rows: [], columns: [] }, null, null, actionOptions);
        }
      });
  };
})();`

const pgwebProxyFixScript = pgwebEnterFixScript + "\n" + pgwebActivityFixScript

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
	cfg               config.PostgreSQLConsoleConfig
	listServices      listServicesFunc
	environmentExists environmentExistsFunc
	getSecret         getSecretFunc
	secretBroker      *secretbroker.Broker
	nameTemplate      *template.Template
}

type LaunchResponse struct {
	URL         string `json:"url"`
	ProxyPath   string `json:"proxy_path"`
	Status      string `json:"status"`
	Environment string `json:"environment"`
	Server      string `json:"server"`
	ExpiresAt   string `json:"expiresAt"`
}

type Config struct {
	ConsoleConfig     config.PostgreSQLConsoleConfig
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
		consoleConfig.SecretName = "postgresql"
	}
	if strings.TrimSpace(consoleConfig.SecretUserKey) == "" {
		consoleConfig.SecretUserKey = "username"
	}
	if strings.TrimSpace(consoleConfig.SecretPasswordKey) == "" {
		consoleConfig.SecretPasswordKey = "password"
	}
	if strings.TrimSpace(consoleConfig.SecretDatabaseKey) == "" {
		consoleConfig.SecretDatabaseKey = "database"
	}

	sessionTTL := 10 * time.Minute
	if consoleConfig.SessionTTL != "" {
		parsed, err := time.ParseDuration(consoleConfig.SessionTTL)
		if err != nil {
			return nil, fmt.Errorf("invalid postgresql_console.session_ttl: %w", err)
		}
		if parsed <= 0 {
			return nil, fmt.Errorf("postgresql_console.session_ttl must be positive")
		}
		sessionTTL = parsed
	}

	idleTimeout := 15 * time.Minute
	if consoleConfig.IdleTimeout != "" {
		parsed, err := time.ParseDuration(consoleConfig.IdleTimeout)
		if err != nil {
			return nil, fmt.Errorf("invalid postgresql_console.idle_timeout: %w", err)
		}
		if parsed <= 0 {
			return nil, fmt.Errorf("postgresql_console.idle_timeout must be positive")
		}
		idleTimeout = parsed
	}

	cleanupInterval := 30 * time.Second
	if consoleConfig.CleanupInterval != "" {
		parsed, err := time.ParseDuration(consoleConfig.CleanupInterval)
		if err != nil {
			return nil, fmt.Errorf("invalid postgresql_console.cleanup_interval: %w", err)
		}
		if parsed <= 0 {
			return nil, fmt.Errorf("postgresql_console.cleanup_interval must be positive")
		}
		cleanupInterval = parsed
	}

	readinessTimeout := 60 * time.Second
	if consoleConfig.ReadinessTimeout != "" {
		parsed, err := time.ParseDuration(consoleConfig.ReadinessTimeout)
		if err != nil {
			return nil, fmt.Errorf("invalid postgresql_console.readiness_timeout: %w", err)
		}
		if parsed <= 0 {
			return nil, fmt.Errorf("postgresql_console.readiness_timeout must be positive")
		}
		readinessTimeout = parsed
	}

	if cfg.Kubernetes == nil {
		return nil, fmt.Errorf("postgresql console requires kubernetes client")
	}

	logger := cfg.Logger
	if logger == nil {
		logger = zap.NewNop()
	}

	var nameTemplate *template.Template
	if strings.TrimSpace(consoleConfig.SecretNameTemplate) != "" {
		tmpl, err := template.New("pg_secret_name").Parse(consoleConfig.SecretNameTemplate)
		if err != nil {
			return nil, fmt.Errorf("invalid postgresql_console.secret_name_template: %w", err)
		}
		nameTemplate = tmpl
	}

	return &Handler{
		cfg:               consoleConfig,
		listServices:      cfg.ListServices,
		environmentExists: cfg.EnvironmentExists,
		getSecret:         cfg.GetSecret,
		secretBroker:      cfg.SecretBroker,
		SpawnedBase: console.SpawnedBase{
			K8s:                cfg.Kubernetes,
			Logger:             logger,
			SessionStore:       nonNilSessionStore(cfg.SessionStore),
			Instances:          map[string]*console.Instance{},
			SessionTTL:         sessionTTL,
			IdleTimeout:        idleTimeout,
			CleanupInterval:    cleanupInterval,
			ReadinessTimeout:   readinessTimeout,
			TerminationTimeout: 10 * time.Second,
			SessionPrefix:      sessionPrefix,
			ReadyErrorPrefix:   "postgresql console",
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
		console.ErrorResponse(w, http.StatusServiceUnavailable, "postgresql console is disabled")
		return
	}

	environmentName = strings.TrimSpace(environmentName)
	if environmentName == "" {
		console.ErrorResponse(w, http.StatusBadRequest, "environment is required")
		return
	}

	if strings.TrimSpace(h.cfg.Image) == "" {
		console.ErrorResponse(w, http.StatusServiceUnavailable, "postgresql console image is not configured")
		return
	}

	inst, err := h.ensureInstance(r.Context(), environmentName)
	if err != nil {
		logger.Warn("postgresql console launch failed", zap.Error(err), zap.String("environment", environmentName))
		switch {
		case errors.Is(err, errNoEnvironment):
			console.ErrorResponse(w, http.StatusNotFound, err.Error())
		case errors.Is(err, errNoPgService):
			console.ErrorResponse(w, http.StatusNotFound, "no postgresql service found for this environment")
		case errors.Is(err, errNoSecretName):
			console.ErrorResponse(w, http.StatusInternalServerError, "postgresql credentials secret name is not configured")
		case errors.Is(err, errNoCredentials):
			console.ErrorResponse(w, http.StatusFailedDependency, "postgresql credentials not found in secret")
		default:
			console.ErrorResponse(w, http.StatusServiceUnavailable, "postgresql console is unavailable")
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
		logger.Warn("failed to store postgresql console session", zap.Error(err))
		console.ErrorResponse(w, http.StatusInternalServerError, "failed to create console session")
		return
	}

	response := LaunchResponse{
		URL:         "/api/admin/postgresql/console/" + url.PathEscape(environmentName) + "/proxy/?token=" + url.QueryEscape(token),
		ProxyPath:   "/proxy/postgresql/" + url.PathEscape(environmentName),
		Status:      "available",
		Environment: environmentName,
		Server:      inst.Host,
		ExpiresAt:   now.Add(h.SessionTTL).Format(time.RFC3339),
	}

	logger.Info("created postgresql console session", zap.String("environment", environmentName))

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(response)
}

func (h *Handler) ProxyHandler(w http.ResponseWriter, r *http.Request, environmentName string) {
	logger := logging.FromRequest(r, h.Logger)
	if !h.cfg.Enabled {
		console.ErrorResponse(w, http.StatusServiceUnavailable, "postgresql console is disabled")
		return
	}

	environmentName = strings.TrimSpace(environmentName)
	if environmentName == "" {
		console.ErrorResponse(w, http.StatusBadRequest, "environment is required")
		return
	}

	token := strings.TrimSpace(r.URL.Query().Get("token"))

	if h.environmentExists != nil && !h.environmentExists(environmentName) {
		console.ErrorResponse(w, http.StatusNotFound, errNoEnvironment.Error())
		return
	}

	var inst *console.Instance
	var err error
	if token == "" {
		existing, ok := h.GetInstance(environmentName)
		if !ok {
			console.ErrorResponse(w, http.StatusNotFound, errNoActiveSession.Error())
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

		inst, err = h.ensureInstance(r.Context(), environmentName)
		if err != nil {
			logger.Warn("postgresql console proxy bootstrap failed", zap.Error(err))
			console.ErrorResponse(w, http.StatusServiceUnavailable, "postgresql console is unavailable")
			return
		}
		h.touchSession(token)
	}

	h.TouchInstance(environmentName, time.Now().UTC())

	target := &url.URL{
		Scheme: "http",
		Host:   net.JoinHostPort(inst.Host, strconv.Itoa(int(inst.Port))),
		Path:   "/",
	}

	apiRoutePrefix := "/api/admin/postgresql/console/" + url.PathEscape(environmentName) + "/proxy"
	legacyRoutePrefix := "/proxy/postgresql/" + url.PathEscape(environmentName)

	routePrefix := apiRoutePrefix
	if strings.HasPrefix(r.URL.Path, legacyRoutePrefix) {
		routePrefix = legacyRoutePrefix
	}
	if r.Method == http.MethodHead && isPostgreSQLConsoleRootPath(r.URL.Path, routePrefix) {
		w.WriteHeader(http.StatusOK)
		return
	}
	if r.URL.Path == routePrefix {
		redirect := *r.URL
		redirect.Path = routePrefix + "/"
		http.Redirect(w, r, redirect.String(), http.StatusTemporaryRedirect)
		return
	}

	proxy := &httputil.ReverseProxy{
		Director: func(req *http.Request) {
			req.URL.Scheme = target.Scheme
			req.URL.Host = target.Host
			req.Host = target.Host

			rewritten := strings.TrimPrefix(req.URL.Path, routePrefix)
			rewritten = strings.TrimPrefix(rewritten, "/")
			if rewritten == "" {
				rewritten = "/"
			} else {
				rewritten = path.Clean("/" + rewritten)
			}
			req.URL.Path = singleJoiningSlash(target.Path, rewritten)
			req.URL.RawPath = ""
			req.RequestURI = ""
			query := req.URL.Query()
			query.Del("token")
			req.URL.RawQuery = query.Encode()
			console.SetForwardHeaders(req, r.RemoteAddr)
		},
		ModifyResponse: func(response *http.Response) error {
			contentType := response.Header.Get("Content-Type")
			if !strings.Contains(strings.ToLower(contentType), "text/html") {
				return nil
			}
			if len(pgwebProxyFixScript) == 0 {
				return nil
			}

			body, err := io.ReadAll(response.Body)
			if err != nil {
				return err
			}
			_ = response.Body.Close()
			html := string(body)
			injection := "<script>" + pgwebProxyFixScript + "</script>"
			if marker := strings.Index(strings.ToLower(html), "</body>"); marker >= 0 {
				html = html[:marker] + injection + html[marker:]
			} else {
				html += injection
			}

			response.Body = io.NopCloser(bytes.NewReader([]byte(html)))
			response.ContentLength = int64(len(html))
			response.Header.Set("Content-Length", strconv.FormatInt(int64(len(html)), 10))
			response.Header.Del("Transfer-Encoding")
			return nil
		},
		ErrorHandler: func(writer http.ResponseWriter, request *http.Request, err error) {
			logging.FromRequest(request, h.Logger).Warn("postgresql console proxy error", zap.Error(err))
			console.ErrorResponse(writer, http.StatusBadGateway, "postgresql console proxy request failed")
		},
	}
	proxy.ServeHTTP(w, r)
}

func isPostgreSQLConsoleRootPath(requestPath, routePrefix string) bool {
	return requestPath == routePrefix || requestPath == routePrefix+"/"
}

func singleJoiningSlash(a, b string) string {
	if a == "" {
		a = "/"
	}
	if a == "/" {
		return path.Clean("/" + strings.TrimLeft(b, "/"))
	}
	return path.Clean(a + "/" + strings.TrimLeft(b, "/"))
}

// ---- instance lifecycle -------------------------------------------------------

func (h *Handler) ensureInstance(ctx context.Context, envName string) (*console.Instance, error) {
	if strings.TrimSpace(h.cfg.Image) == "" {
		return nil, errNoImage
	}

	if h.environmentExists != nil && !h.environmentExists(envName) {
		return nil, errNoEnvironment
	}

	var tracked *console.Instance
	h.InstanceMu.Lock()
	if cur, ok := h.Instances[envName]; ok {
		cur.LastAccess = time.Now().UTC()
		tracked = cur
	}
	h.InstanceMu.Unlock()
	if tracked != nil {
		exists, err := h.trackedDeploymentExists(ctx, envName, tracked)
		if err != nil {
			return nil, err
		}
		if exists {
			return tracked, h.WaitForReady(ctx, tracked.Namespace, tracked.Deployment)
		}
	}

	pgSvc, err := h.resolvePgService(envName)
	if err != nil {
		return nil, err
	}

	pgNS := strings.TrimSpace(pgSvc.Namespace)
	if pgNS == "" {
		return nil, errNoPgService
	}
	pgHost := pgSvc.Name + "." + pgNS + ".svc.cluster.local"
	pgPort := h.cfg.PgPort
	if pgPort <= 0 {
		pgPort = 5432
	}

	// Credentials are required for pgweb
	secretName, err := h.resolveSecretName(envName, pgNS)
	if err != nil {
		return nil, err
	}
	credsNS := h.resolveCredentialsNamespace(pgNS)
	username, password, database, err := h.getCredentials(ctx, envName, credsNS, secretName)
	if err != nil {
		return nil, fmt.Errorf("postgresql credentials unavailable: %w", err)
	}
	if database == "" {
		database = console.NonEmptyOrDefault(h.cfg.DefaultDatabase, "postgres")
	}

	spawnNamespace := strings.TrimSpace(h.cfg.PodNamespace)
	if spawnNamespace == "" {
		spawnNamespace = pgNS
	}
	instName := instanceName(envName)

	created := &console.Instance{
		Environment: envName,
		Namespace:   spawnNamespace,
		Deployment:  instName,
		Service:     instName,
		Host:        instName + "." + spawnNamespace + ".svc.cluster.local",
		Port:        pgwebServicePort,
		LastAccess:  time.Now().UTC(),
	}

	dbURL := fmt.Sprintf("postgres://%s:%s@%s:%d/%s?sslmode=disable",
		url.PathEscape(username), url.PathEscape(password), pgHost, pgPort, url.PathEscape(database))

	if err := h.ensureResources(ctx, created, dbURL); err != nil {
		return nil, err
	}

	h.InstanceMu.Lock()
	if existing, ok := h.Instances[envName]; ok {
		existing.LastAccess = time.Now().UTC()
		h.InstanceMu.Unlock()
		return existing, h.WaitForReady(ctx, existing.Namespace, existing.Deployment)
	}
	h.Instances[envName] = created
	h.InstanceMu.Unlock()

	return created, h.WaitForReady(ctx, created.Namespace, created.Deployment)
}

func (h *Handler) trackedDeploymentExists(ctx context.Context, envName string, inst *console.Instance) (bool, error) {
	if inst == nil {
		h.InstanceMu.Lock()
		delete(h.Instances, envName)
		h.InstanceMu.Unlock()
		return false, nil
	}
	if _, err := h.K8s.AppsV1().Deployments(inst.Namespace).Get(ctx, inst.Deployment, metav1.GetOptions{}); err != nil {
		if !apierrors.IsNotFound(err) {
			return false, err
		}
		h.InstanceMu.Lock()
		if h.Instances[envName] == inst {
			delete(h.Instances, envName)
		}
		h.InstanceMu.Unlock()
		return false, nil
	}
	return true, nil
}

func (h *Handler) ensureResources(ctx context.Context, inst *console.Instance, databaseURL string) error {
	rCtx, cancel := context.WithTimeout(ctx, h.ReadinessTimeout)
	defer cancel()

	labels := instanceLabels(inst.Environment)
	replicas := int32(1)

	desired := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: inst.Deployment, Namespace: inst.Namespace, Labels: labels},
		Spec: appsv1.DeploymentSpec{
			Replicas: &replicas,
			Selector: &metav1.LabelSelector{MatchLabels: labels},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: labels},
				Spec: corev1.PodSpec{
					SecurityContext: &corev1.PodSecurityContext{
						RunAsNonRoot: console.BoolPtr(true),
						RunAsUser:    console.Int64Ptr(1000),
					},
					Containers: []corev1.Container{{
						Name:            "pgweb",
						Image:           h.cfg.Image,
						ImagePullPolicy: console.ParseImagePullPolicy(h.cfg.ImagePullPolicy),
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
						Ports: []corev1.ContainerPort{{
							Name: "http", ContainerPort: pgwebTargetPort, Protocol: corev1.ProtocolTCP,
						}},
						Env: []corev1.EnvVar{
							{Name: "PGWEB_DATABASE_URL", Value: databaseURL},
						},
						Args: []string{"--bind=0.0.0.0", fmt.Sprintf("--listen=%d", pgwebTargetPort)},
						ReadinessProbe: &corev1.Probe{
							ProbeHandler: corev1.ProbeHandler{
								HTTPGet: &corev1.HTTPGetAction{Path: "/", Port: intstr.FromInt32(pgwebTargetPort)},
							},
							InitialDelaySeconds: 5, PeriodSeconds: 5, TimeoutSeconds: 2, FailureThreshold: 12,
						},
					}},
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
		if apierrors.IsAlreadyExists(err) {
			current, getErr := h.K8s.AppsV1().Deployments(inst.Namespace).Get(rCtx, inst.Deployment, metav1.GetOptions{})
			if getErr != nil {
				return getErr
			}
			desired.ResourceVersion = current.ResourceVersion
			desired.Annotations = current.Annotations
			if desired.Labels == nil {
				desired.Labels = map[string]string{}
			}
			for key, value := range current.Labels {
				if _, ok := desired.Labels[key]; !ok {
					desired.Labels[key] = value
				}
			}
			if _, updateErr := h.K8s.AppsV1().Deployments(inst.Namespace).Update(rCtx, desired, metav1.UpdateOptions{}); updateErr != nil {
				return updateErr
			}
		} else {
			return err
		}
	}

	svc := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Name: inst.Service, Namespace: inst.Namespace, Labels: labels},
		Spec: corev1.ServiceSpec{
			Type: corev1.ServiceTypeClusterIP, Selector: labels,
			Ports: []corev1.ServicePort{{
				Name: "http", Port: pgwebServicePort, TargetPort: intstr.FromInt32(pgwebTargetPort), Protocol: corev1.ProtocolTCP,
			}},
		},
	}
	if _, err := h.K8s.CoreV1().Services(inst.Namespace).Create(rCtx, svc, metav1.CreateOptions{}); err != nil {
		if apierrors.IsAlreadyExists(err) {
			current, getErr := h.K8s.CoreV1().Services(inst.Namespace).Get(rCtx, inst.Service, metav1.GetOptions{})
			if getErr != nil {
				return getErr
			}
			svc.ResourceVersion = current.ResourceVersion
			svc.Spec.ClusterIP = current.Spec.ClusterIP
			svc.Spec.ClusterIPs = current.Spec.ClusterIPs
			svc.Spec.IPFamilies = current.Spec.IPFamilies
			svc.Spec.IPFamilyPolicy = current.Spec.IPFamilyPolicy
			if _, updateErr := h.K8s.CoreV1().Services(inst.Namespace).Update(rCtx, svc, metav1.UpdateOptions{}); updateErr != nil {
				return updateErr
			}
		} else {
			return err
		}
	}

	h.Logger.Info("ensured postgresql console instance", zap.String("environment", inst.Environment))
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
			h.Logger.Warn("failed to cleanup postgresql console instance", zap.String("environment", env), zap.Error(err))
			continue
		}
		cancel()
		delete(h.Instances, env)
		h.Logger.Info("cleaned up idle postgresql console instance", zap.String("environment", env))
	}
	h.CleanupExpiredSessions(sessionPrefix, now)
}

// ---- helpers ------------------------------------------------------------------

func (h *Handler) resolvePgService(envName string) (environment.Service, error) {
	if h.listServices == nil {
		return environment.Service{}, errNoPgService
	}
	services := h.listServices(envName)
	matching := make([]environment.Service, 0)
	for _, svc := range services {
		if svc.Kind == environment.ServiceKindPostgres {
			matching = append(matching, svc)
		}
	}
	if len(matching) == 0 {
		h.Logger.Warn(
			"no postgresql service for environment",
			zap.String("environment", envName),
			zap.Int("total_services", len(services)),
			zap.Strings("kinds", environment.ServiceKinds(services)),
		)
		return environment.Service{}, errNoPgService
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
	if h.cfg.SecretName != "" {
		return h.cfg.SecretName, nil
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

func (h *Handler) resolveCredentialsNamespace(svcNamespace string) string {
	if sn := strings.TrimSpace(h.cfg.SecretNamespace); sn != "" {
		return sn
	}
	if svcNamespace != "" {
		return svcNamespace
	}
	return "default"
}

func (h *Handler) getCredentials(ctx context.Context, envName, namespace, secretName string) (username, password, database string, err error) {
	if h.secretBroker != nil {
		credentials, e := h.secretBroker.GetCredentials(ctx, secretbroker.CredentialsRequest{
			Tool:            secretbroker.ToolPostgreSQL,
			Environment:     envName,
			Namespace:       namespace,
			Name:            secretName,
			UsernameKey:     h.cfg.SecretUserKey,
			PasswordKey:     h.cfg.SecretPasswordKey,
			DatabaseKey:     h.cfg.SecretDatabaseKey,
			DefaultUsername: h.cfg.DefaultUsername,
		})
		if e != nil {
			return "", "", "", e
		}
		return credentials.Username, credentials.Password, credentials.Database, nil
	}
	if h.getSecret == nil {
		return "", "", "", errNoCredentials
	}
	secret, e := h.getSecret(namespace, secretName)
	if e != nil {
		return "", "", "", e
	}
	un, ok := console.SecretStringValue(secret, h.cfg.SecretUserKey)
	if !ok || un == "" {
		if def := strings.TrimSpace(h.cfg.DefaultUsername); def != "" {
			un = def
		} else {
			return "", "", "", errNoCredentials
		}
	}
	pw, ok := console.SecretStringValue(secret, h.cfg.SecretPasswordKey)
	if !ok || pw == "" {
		return "", "", "", errNoCredentials
	}
	db, _ := console.SecretStringValue(secret, h.cfg.SecretDatabaseKey)
	return un, pw, db, nil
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
	return "admin-gateway-pgweb-" + console.SanitizeDNSLabel(envName)
}

func instanceLabels(envName string) map[string]string {
	safe := console.SanitizeDNSLabel(envName)
	return map[string]string{
		"app.kubernetes.io/name":       "admin-gateway-pgweb",
		"app.kubernetes.io/instance":   safe,
		"app.kubernetes.io/part-of":    "admin-gateway",
		"admin-gateway.io/environment": safe,
		"admin-gateway.io/component":   "postgresql-console",
	}
}

func nonNilSessionStore(store sessionstore.Store) sessionstore.Store {
	if store != nil {
		return store
	}
	return sessionstore.NewMemoryStore()
}

const sessionPrefix = "postgresql:"

var (
	errNoPgService     = fmt.Errorf("no postgresql service for environment")
	errNoEnvironment   = fmt.Errorf("environment not found")
	errNoActiveSession = fmt.Errorf("no postgresql console session active — launch one from the environment Details page")
	errNoSecretName    = fmt.Errorf("postgresql credentials secret name is not configured")
	errNoCredentials   = fmt.Errorf("postgresql credentials not found")
	errNoImage         = fmt.Errorf("postgresql console image is not configured")
)
