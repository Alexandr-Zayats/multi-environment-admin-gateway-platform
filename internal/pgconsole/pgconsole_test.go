package pgconsole

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/config"
	"github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/console"
	"github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/environment"
	"github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/secretbroker"
	"go.uber.org/zap"
	appsv1 "k8s.io/api/apps/v1"
	v1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	kubefake "k8s.io/client-go/kubernetes/fake"
	ktesting "k8s.io/client-go/testing"
)

type testSecretGetter struct {
	secret *v1.Secret
}

func (g *testSecretGetter) Get(context.Context, string, string) (*v1.Secret, error) {
	return g.secret, nil
}

func TestCreateLaunchHandlerReturns503WhenImageMissing(t *testing.T) {
	h, err := New(Config{
		ConsoleConfig: config.PostgreSQLConsoleConfig{
			Enabled:           true,
			Image:             "",
			SecretName:        "backend-postgresql",
			SecretUserKey:     "username",
			SecretPasswordKey: "password",
		},
		ListServices: func(string) []environment.Service {
			return []environment.Service{{
				Name:        "postgres",
				Kind:        environment.ServiceKindPostgres,
				Environment: "kan-1733",
				Namespace:   "kan-1733-cms",
			}}
		},
		GetSecret: func(string, string) (*v1.Secret, error) {
			return &v1.Secret{Data: map[string][]byte{
				"username": []byte("u"),
				"password": []byte("p"),
			}}, nil
		},
		Kubernetes: kubefake.NewSimpleClientset(),
		Logger:     zap.NewNop(),
	})
	if err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest(http.MethodPost, "/api/admin/postgresql/console/kan-1733/launch", nil)
	rec := httptest.NewRecorder()
	h.CreateLaunchHandler(rec, req, "kan-1733")

	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected %d, got %d", http.StatusServiceUnavailable, rec.Code)
	}
}

func TestNewUsesBitnamiPostgreSQLSecretDefaults(t *testing.T) {
	h, err := New(Config{
		ConsoleConfig: config.PostgreSQLConsoleConfig{
			Enabled: true,
			Image:   "sosedoff/pgweb:latest",
		},
		GetSecret: func(namespace, name string) (*v1.Secret, error) {
			if namespace != "dev-cms" || name != "postgresql" {
				t.Fatalf("unexpected secret lookup %s/%s", namespace, name)
			}
			return &v1.Secret{Data: map[string][]byte{
				"username": []byte("u"),
				"password": []byte("p"),
			}}, nil
		},
		Kubernetes: kubefake.NewSimpleClientset(),
		Logger:     zap.NewNop(),
	})
	if err != nil {
		t.Fatal(err)
	}

	secretName, err := h.resolveSecretName("dev-cms", "dev-cms")
	if err != nil {
		t.Fatal(err)
	}
	if secretName != "postgresql" {
		t.Fatalf("secretName = %q, expected postgresql", secretName)
	}
	username, password, database, err := h.getCredentials(context.Background(), "dev-cms", "dev-cms", secretName)
	if err != nil {
		t.Fatal(err)
	}
	if username != "u" || password != "p" || database != "" {
		t.Fatalf("credentials = %q/%q database=%q", username, password, database)
	}
}

func TestGetCredentialsUsesDefaultUsernameWithSecretBroker(t *testing.T) {
	broker := secretbroker.New(secretbroker.Options{
		Providers: []secretbroker.Provider{
			secretbroker.NewKubernetesProviderWithGetter(&testSecretGetter{
				secret: &v1.Secret{
					Data: map[string][]byte{
						"password": []byte("secret"),
					},
				},
			}),
		},
	})

	h, err := New(Config{
		ConsoleConfig: config.PostgreSQLConsoleConfig{
			Enabled:           true,
			Image:             "sosedoff/pgweb:0.15.0",
			SecretName:        "backend-postgresql",
			SecretUserKey:     "username",
			SecretPasswordKey: "password",
			DefaultUsername:   "postgres",
		},
		Kubernetes:   kubefake.NewSimpleClientset(),
		SecretBroker: broker,
		Logger:       zap.NewNop(),
	})
	if err != nil {
		t.Fatal(err)
	}

	user, password, _, err := h.getCredentials(context.Background(), "kan-1733", "kan-1733-cms", "backend-postgresql")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if user != "postgres" {
		t.Fatalf("expected user %q, got %q", "postgres", user)
	}
	if password != "secret" {
		t.Fatalf("expected password %q, got %q", "secret", password)
	}
}

func TestResolveCredentialsNamespaceIgnoresPodNamespace(t *testing.T) {
	h := &Handler{cfg: config.PostgreSQLConsoleConfig{PodNamespace: "admin-gateway"}}

	if got := h.resolveCredentialsNamespace("kan-1733-cms"); got != "kan-1733-cms" {
		t.Fatalf("resolveCredentialsNamespace = %q, expected service namespace", got)
	}
}

func TestEnsureResourcesBuildsDatabaseURL(t *testing.T) {
	k8sClient := kubefake.NewSimpleClientset()
	h, err := New(Config{
		ConsoleConfig: config.PostgreSQLConsoleConfig{
			Enabled: true,
			Image:   "sosedoff/pgweb:latest",
		},
		Kubernetes: k8sClient,
		Logger:     zap.NewNop(),
	})
	if err != nil {
		t.Fatal(err)
	}

	inst := &console.Instance{
		Environment: "kan-1733",
		Namespace:   "kan-1733-cms",
		Deployment:  instanceName("kan-1733"),
		Service:     instanceName("kan-1733"),
	}

	databaseURL := "postgres://admin:secret@postgres.kan-1733-cms.svc.cluster.local:5432/example?sslmode=disable"
	if err := h.ensureResources(context.Background(), inst, databaseURL); err != nil {
		t.Fatalf("ensureResources failed: %v", err)
	}

	dep, err := k8sClient.AppsV1().Deployments(inst.Namespace).Get(context.Background(), inst.Deployment, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get Deployment: %v", err)
	}
	got := envVarValue(dep, "PGWEB_DATABASE_URL")
	if got != databaseURL {
		t.Fatalf("unexpected PGWEB_DATABASE_URL=%q, expected=%q", got, databaseURL)
	}
	if !hasPoolToleration(dep.Spec.Template.Spec.Tolerations) {
		t.Fatalf("expected pool NoSchedule toleration")
	}
}

func TestEnsureResourcesUpdatesExistingDatabaseURL(t *testing.T) {
	k8sClient := kubefake.NewSimpleClientset()
	h, err := New(Config{
		ConsoleConfig: config.PostgreSQLConsoleConfig{
			Enabled: true,
			Image:   "sosedoff/pgweb:latest",
		},
		Kubernetes: k8sClient,
		Logger:     zap.NewNop(),
	})
	if err != nil {
		t.Fatal(err)
	}

	inst := &console.Instance{
		Environment: "kan-1733",
		Namespace:   "kan-1733-cms",
		Deployment:  instanceName("kan-1733"),
		Service:     instanceName("kan-1733"),
	}

	oldURL := "postgres://admin:secret@postgres.kan-1733-cms.svc.cluster.local:5432/cms?sslmode=disable"
	if err := h.ensureResources(context.Background(), inst, oldURL); err != nil {
		t.Fatalf("ensureResources old url failed: %v", err)
	}

	newURL := "postgres://admin:secret@postgres.kan-1733-cms.svc.cluster.local:5432/heimdall?sslmode=disable"
	if err := h.ensureResources(context.Background(), inst, newURL); err != nil {
		t.Fatalf("ensureResources new url failed: %v", err)
	}

	dep, err := k8sClient.AppsV1().Deployments(inst.Namespace).Get(context.Background(), inst.Deployment, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get Deployment: %v", err)
	}
	if got := envVarValue(dep, "PGWEB_DATABASE_URL"); got != newURL {
		t.Fatalf("unexpected PGWEB_DATABASE_URL=%q, expected=%q", got, newURL)
	}
}

func TestEnsureInstanceRecreatesTrackedInstanceWhenDeploymentMissing(t *testing.T) {
	k8sClient := readyPgFakeClient()
	stale := &console.Instance{
		Environment: "dev-cms",
		Namespace:   "admin-gateway",
		Deployment:  instanceName("dev-cms"),
		Service:     instanceName("dev-cms"),
		Host:        instanceName("dev-cms") + ".admin-gateway.svc.cluster.local",
		Port:        pgwebServicePort,
	}
	h, err := New(Config{
		ConsoleConfig: config.PostgreSQLConsoleConfig{
			Enabled:           true,
			PodNamespace:      "admin-gateway",
			Image:             "sosedoff/pgweb:latest",
			SecretName:        "postgresql",
			SecretUserKey:     "username",
			SecretPasswordKey: "password",
			ReadinessTimeout:  "2s",
		},
		ListServices: func(_ string) []environment.Service {
			return []environment.Service{{
				Name:        "postgresql",
				Kind:        environment.ServiceKindPostgres,
				Environment: "dev-cms",
				Namespace:   "dev-cms",
			}}
		},
		GetSecret: func(namespace, name string) (*v1.Secret, error) {
			if namespace != "dev-cms" || name != "postgresql" {
				t.Fatalf("unexpected secret lookup %s/%s", namespace, name)
			}
			return &v1.Secret{Data: map[string][]byte{
				"username": []byte("demo-platform"),
				"password": []byte("secret"),
			}}, nil
		},
		Kubernetes:        k8sClient,
		EnvironmentExists: func(string) bool { return true },
		Logger:            zap.NewNop(),
	})
	if err != nil {
		t.Fatal(err)
	}
	h.Instances["dev-cms"] = stale

	instance, err := h.ensureInstance(context.Background(), "dev-cms")
	if err != nil {
		t.Fatalf("ensureInstance failed: %v", err)
	}
	if instance == stale {
		t.Fatal("expected stale tracked instance to be replaced")
	}
	if h.Instances["dev-cms"] != instance {
		t.Fatal("expected recreated instance to be tracked")
	}
	if _, err := k8sClient.AppsV1().Deployments("admin-gateway").Get(context.Background(), instance.Deployment, metav1.GetOptions{}); err != nil {
		t.Fatalf("expected recreated Deployment: %v", err)
	}
	if _, err := k8sClient.CoreV1().Services("admin-gateway").Get(context.Background(), instance.Service, metav1.GetOptions{}); err != nil {
		t.Fatalf("expected recreated Service: %v", err)
	}
}

func TestProxyHandlerReturnsNoActiveSessionWithoutLaunch(t *testing.T) {
	h, err := New(Config{
		ConsoleConfig: config.PostgreSQLConsoleConfig{
			Enabled: true,
			Image:   "sosedoff/pgweb:latest",
		},
		EnvironmentExists: func(name string) bool { return true },
		Kubernetes:        kubefake.NewSimpleClientset(),
		Logger:            zap.NewNop(),
	})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "/proxy/postgresql/kan-1733", nil)
	rec := httptest.NewRecorder()

	h.ProxyHandler(rec, req, "kan-1733")

	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected %d, got %d", http.StatusNotFound, rec.Code)
	}
	var body struct {
		Error string `json:"error"`
	}
	if err := json.NewDecoder(rec.Result().Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if body.Error != errNoActiveSession.Error() {
		t.Fatalf("unexpected error: %q", body.Error)
	}
}

func TestProxyHandlerReturnsEnvironmentNotFoundWhenLookupFails(t *testing.T) {
	h, err := New(Config{
		ConsoleConfig: config.PostgreSQLConsoleConfig{
			Enabled: true,
			Image:   "sosedoff/pgweb:latest",
		},
		EnvironmentExists: func(name string) bool { return false },
		Kubernetes:        kubefake.NewSimpleClientset(),
		Logger:            zap.NewNop(),
	})
	if err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest(http.MethodGet, "/proxy/postgresql/unknown", nil)
	rec := httptest.NewRecorder()

	h.ProxyHandler(rec, req, "unknown")

	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected %d, got %d", http.StatusNotFound, rec.Code)
	}
	var body struct {
		Error string `json:"error"`
	}
	if err := json.NewDecoder(rec.Result().Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if body.Error != errNoEnvironment.Error() {
		t.Fatalf("unexpected error: %q", body.Error)
	}
}

func TestProxyHandlerUsesExistingSessionInstance(t *testing.T) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to bind test listener: %v", err)
	}

	upstream := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("ok"))
	}))
	upstream.Listener = listener
	upstream.Start()
	defer upstream.Close()
	parsed, err := url.Parse(upstream.URL)
	if err != nil {
		t.Fatal(err)
	}
	host, port, err := net.SplitHostPort(parsed.Host)
	if err != nil {
		t.Fatal(err)
	}
	instancePort, err := strconv.Atoi(port)
	if err != nil {
		t.Fatal(err)
	}

	h, err := New(Config{
		ConsoleConfig: config.PostgreSQLConsoleConfig{
			Enabled: true,
		},
		EnvironmentExists: func(name string) bool { return true },
		Kubernetes:        kubefake.NewSimpleClientset(),
		Logger:            zap.NewNop(),
	})
	if err != nil {
		t.Fatal(err)
	}
	h.Instances["kan-1733"] = &console.Instance{
		Environment: "kan-1733",
		Namespace:   "kan-1733-cms",
		Deployment:  "admin-gateway-pgweb-kan-1733",
		Service:     "admin-gateway-pgweb-kan-1733",
		Host:        host,
		Port:        int32(instancePort),
	}

	req := httptest.NewRequest(http.MethodGet, "/proxy/postgresql/kan-1733/status", nil)
	rec := httptest.NewRecorder()
	h.ProxyHandler(rec, req, "kan-1733")

	if rec.Code != http.StatusOK {
		t.Fatalf("expected %d, got %d", http.StatusOK, rec.Code)
	}
	if got := rec.Body.String(); got != "ok" {
		t.Fatalf("unexpected response body: %q", got)
	}
}

func TestProxyHandlerInjectsPgwebCompatibilityScripts(t *testing.T) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to bind test listener: %v", err)
	}

	upstream := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte("<!doctype html><html><body><main>pgweb</main></body></html>"))
	}))
	upstream.Listener = listener
	upstream.Start()
	defer upstream.Close()
	parsed, err := url.Parse(upstream.URL)
	if err != nil {
		t.Fatal(err)
	}
	host, port, err := net.SplitHostPort(parsed.Host)
	if err != nil {
		t.Fatal(err)
	}
	instancePort, err := strconv.Atoi(port)
	if err != nil {
		t.Fatal(err)
	}

	h, err := New(Config{
		ConsoleConfig: config.PostgreSQLConsoleConfig{
			Enabled: true,
		},
		EnvironmentExists: func(name string) bool { return true },
		Kubernetes:        kubefake.NewSimpleClientset(),
		Logger:            zap.NewNop(),
	})
	if err != nil {
		t.Fatal(err)
	}
	h.Instances["kan-1733"] = &console.Instance{
		Environment: "kan-1733",
		Namespace:   "kan-1733-cms",
		Deployment:  "admin-gateway-pgweb-kan-1733",
		Service:     "admin-gateway-pgweb-kan-1733",
		Host:        host,
		Port:        int32(instancePort),
	}

	req := httptest.NewRequest(http.MethodGet, "/proxy/postgresql/kan-1733/", nil)
	rec := httptest.NewRecorder()
	h.ProxyHandler(rec, req, "kan-1733")

	if rec.Code != http.StatusOK {
		t.Fatalf("expected %d, got %d", http.StatusOK, rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "__adminGatewayPgwebEnterFixInstalled") {
		t.Fatalf("expected enter fix script in proxied html")
	}
	if !strings.Contains(body, "__adminGatewayPgwebActivityFixInstalled") {
		t.Fatalf("expected activity fix script in proxied html")
	}
	if !strings.Contains(body, "fetch(\"api/activity\"") {
		t.Fatalf("expected activity fetch fallback in proxied html")
	}
}

func TestProxyHandlerRewritesActivityPath(t *testing.T) {
	var upstreamPath string
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to bind test listener: %v", err)
	}

	upstream := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamPath = r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"columns":["pid"],"rows":[[123]]}`))
	}))
	upstream.Listener = listener
	upstream.Start()
	defer upstream.Close()
	parsed, err := url.Parse(upstream.URL)
	if err != nil {
		t.Fatal(err)
	}
	host, port, err := net.SplitHostPort(parsed.Host)
	if err != nil {
		t.Fatal(err)
	}
	instancePort, err := strconv.Atoi(port)
	if err != nil {
		t.Fatal(err)
	}

	h, err := New(Config{
		ConsoleConfig: config.PostgreSQLConsoleConfig{
			Enabled: true,
		},
		EnvironmentExists: func(name string) bool { return true },
		Kubernetes:        kubefake.NewSimpleClientset(),
		Logger:            zap.NewNop(),
	})
	if err != nil {
		t.Fatal(err)
	}
	h.Instances["dev-cms"] = &console.Instance{
		Environment: "dev-cms",
		Namespace:   "admin-gateway",
		Deployment:  "admin-gateway-pgweb-dev-cms",
		Service:     "admin-gateway-pgweb-dev-cms",
		Host:        host,
		Port:        int32(instancePort),
	}

	req := httptest.NewRequest(http.MethodGet, "/api/admin/postgresql/console/dev-cms/proxy/api/activity?_=123", nil)
	rec := httptest.NewRecorder()
	h.ProxyHandler(rec, req, "dev-cms")

	if rec.Code != http.StatusOK {
		t.Fatalf("expected %d, got %d", http.StatusOK, rec.Code)
	}
	if upstreamPath != "/api/activity" {
		t.Fatalf("unexpected upstream path: %q", upstreamPath)
	}
}

func TestCreateLaunchHandlerReturnsProxyURLWithTrailingSlash(t *testing.T) {
	k8sClient := kubefake.NewSimpleClientset()
	instance := &console.Instance{
		Environment: "dev-cms",
		Namespace:   "admin-gateway",
		Deployment:  instanceName("dev-cms"),
		Service:     instanceName("dev-cms"),
		Host:        "admin-gateway-pgweb-dev-cms.admin-gateway.svc.cluster.local",
		Port:        pgwebServicePort,
	}
	_, _ = k8sClient.AppsV1().Deployments(instance.Namespace).Create(context.Background(), &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: instance.Deployment, Namespace: instance.Namespace},
		Status: appsv1.DeploymentStatus{
			ReadyReplicas: 1,
			Conditions: []appsv1.DeploymentCondition{{
				Type:   appsv1.DeploymentAvailable,
				Status: "True",
			}},
		},
	}, metav1.CreateOptions{})

	h, err := New(Config{
		ConsoleConfig: config.PostgreSQLConsoleConfig{
			Enabled:            true,
			Image:              "sosedoff/pgweb:latest",
			SecretName:         "backend-postgresql",
			SecretUserKey:      "username",
			SecretPasswordKey:  "password",
			SecretNameTemplate: "",
		},
		Kubernetes:        k8sClient,
		EnvironmentExists: func(string) bool { return true },
		Logger:            zap.NewNop(),
	})
	if err != nil {
		t.Fatal(err)
	}
	h.Instances["dev-cms"] = instance

	req := httptest.NewRequest(http.MethodPost, "/api/admin/postgresql/console/dev-cms/launch", nil)
	rec := httptest.NewRecorder()
	h.CreateLaunchHandler(rec, req, "dev-cms")

	if rec.Code != http.StatusCreated {
		t.Fatalf("expected %d, got %d", http.StatusCreated, rec.Code)
	}

	var got struct {
		URL       string `json:"url"`
		ProxyPath string `json:"proxy_path"`
		Status    string `json:"status"`
	}
	if err := json.NewDecoder(rec.Result().Body).Decode(&got); err != nil {
		t.Fatal(err)
	}
	if got.URL == "" || !strings.Contains(got.URL, "/proxy/?token=") {
		t.Fatalf("unexpected launch URL: %q", got.URL)
	}
	if got.ProxyPath != "/proxy/postgresql/dev-cms" {
		t.Fatalf("unexpected proxy path: %q", got.ProxyPath)
	}
	if got.Status != "available" {
		t.Fatalf("unexpected status: %q", got.Status)
	}
}

func TestProxyHandlerRedirectsRootApiPathToTrailingSlash(t *testing.T) {
	h, err := New(Config{
		ConsoleConfig: config.PostgreSQLConsoleConfig{
			Enabled: true,
			Image:   "sosedoff/pgweb:latest",
		},
		EnvironmentExists: func(string) bool { return true },
		Kubernetes:        kubefake.NewSimpleClientset(),
		Logger:            zap.NewNop(),
	})
	if err != nil {
		t.Fatal(err)
	}

	now := time.Now().UTC()
	token := "pg-token"
	if err := h.storeSession(context.Background(), token, session{
		Environment: "dev-cms",
		Host:        "admin-gateway-pgweb-dev-cms.admin-gateway.svc.cluster.local",
		Port:        8080,
		ExpiresAt:   now.Add(time.Minute),
		LastAccess:  now,
	}); err != nil {
		t.Fatalf("failed to store session: %v", err)
	}

	existing := &console.Instance{
		Environment: "dev-cms",
		Namespace:   "admin-gateway",
		Deployment:  "admin-gateway-pgweb-dev-cms",
		Service:     "admin-gateway-pgweb-dev-cms",
		Host:        "admin-gateway-pgweb-dev-cms.admin-gateway.svc.cluster.local",
		Port:        8080,
	}
	h.Instances["dev-cms"] = existing
	_, _ = h.K8s.AppsV1().Deployments(existing.Namespace).Create(context.Background(), &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: existing.Deployment, Namespace: existing.Namespace},
		Status: appsv1.DeploymentStatus{
			ReadyReplicas: 1,
			Conditions: []appsv1.DeploymentCondition{{
				Type:   appsv1.DeploymentAvailable,
				Status: "True",
			}},
		},
	}, metav1.CreateOptions{})

	req := httptest.NewRequest(http.MethodGet, "/api/admin/postgresql/console/dev-cms/proxy?token="+token, nil)
	rec := httptest.NewRecorder()

	h.ProxyHandler(rec, req, "dev-cms")

	if rec.Code != http.StatusTemporaryRedirect {
		t.Fatalf("expected %d, got %d", http.StatusTemporaryRedirect, rec.Code)
	}

	loc := rec.Header().Get("Location")
	if loc == "" {
		t.Fatal("missing Location header")
	}
	if loc != "/api/admin/postgresql/console/dev-cms/proxy/?token="+token {
		t.Fatalf("unexpected redirect location: %q", loc)
	}
}

func TestProxyHandlerHeadRootApiPathReturnsReady(t *testing.T) {
	h, err := New(Config{
		ConsoleConfig: config.PostgreSQLConsoleConfig{
			Enabled: true,
			Image:   "sosedoff/pgweb:latest",
		},
		EnvironmentExists: func(string) bool { return true },
		Kubernetes:        kubefake.NewSimpleClientset(),
		Logger:            zap.NewNop(),
	})
	if err != nil {
		t.Fatal(err)
	}

	now := time.Now().UTC()
	token := "pg-token"
	if err := h.storeSession(context.Background(), token, session{
		Environment: "dev-cms",
		Host:        "admin-gateway-pgweb-dev-cms.admin-gateway.svc.cluster.local",
		Port:        8080,
		ExpiresAt:   now.Add(time.Minute),
		LastAccess:  now,
	}); err != nil {
		t.Fatalf("failed to store session: %v", err)
	}

	existing := &console.Instance{
		Environment: "dev-cms",
		Namespace:   "admin-gateway",
		Deployment:  "admin-gateway-pgweb-dev-cms",
		Service:     "admin-gateway-pgweb-dev-cms",
		Host:        "admin-gateway-pgweb-dev-cms.admin-gateway.svc.cluster.local",
		Port:        8080,
	}
	h.Instances["dev-cms"] = existing
	_, _ = h.K8s.AppsV1().Deployments(existing.Namespace).Create(context.Background(), &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: existing.Deployment, Namespace: existing.Namespace},
		Status: appsv1.DeploymentStatus{
			ReadyReplicas: 1,
			Conditions: []appsv1.DeploymentCondition{{
				Type:   appsv1.DeploymentAvailable,
				Status: "True",
			}},
		},
	}, metav1.CreateOptions{})

	req := httptest.NewRequest(http.MethodHead, "/api/admin/postgresql/console/dev-cms/proxy/?token="+token, nil)
	rec := httptest.NewRecorder()

	h.ProxyHandler(rec, req, "dev-cms")

	if rec.Code != http.StatusOK {
		t.Fatalf("expected %d, got %d", http.StatusOK, rec.Code)
	}
}

func envVarValue(deployment *appsv1.Deployment, name string) string {
	for _, env := range deployment.Spec.Template.Spec.Containers[0].Env {
		if env.Name == name {
			return env.Value
		}
	}
	return ""
}

func hasPoolToleration(tolerations []v1.Toleration) bool {
	for _, tol := range tolerations {
		if tol.Key == "pool" &&
			tol.Operator == v1.TolerationOpExists &&
			tol.Effect == v1.TaintEffectNoSchedule {
			return true
		}
	}
	return false
}

func readyPgFakeClient() *kubefake.Clientset {
	client := kubefake.NewSimpleClientset()
	client.PrependReactor("create", "deployments", func(action ktesting.Action) (bool, runtime.Object, error) {
		create, ok := action.(ktesting.CreateAction)
		if !ok {
			return false, nil, nil
		}
		deployment, ok := create.GetObject().(*appsv1.Deployment)
		if !ok {
			return false, nil, nil
		}
		deployment.Status.ReadyReplicas = 1
		return false, nil, nil
	})
	return client
}
