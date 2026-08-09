package mongoexpress

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/config"
	"github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/console"
	"github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/environment"
	"github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/secretbroker"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	kubefake "k8s.io/client-go/kubernetes/fake"
)

type roundTripperFunc func(*http.Request) (*http.Response, error)

func (f roundTripperFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func readyDeployment(namespace, name string) *appsv1.Deployment {
	return &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: namespace,
		},
		Status: appsv1.DeploymentStatus{
			ReadyReplicas: 1,
		},
	}
}

func readyService(namespace, name string) *corev1.Service {
	return &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: namespace,
		},
	}
}

func envFromDeployment(deployment *appsv1.Deployment, name string) (string, bool) {
	for _, env := range deployment.Spec.Template.Spec.Containers[0].Env {
		if env.Name == name {
			if env.ValueFrom != nil {
				return "", false
			}
			return env.Value, true
		}
	}
	return "", false
}

type testSecretGetter struct {
	secret *corev1.Secret
}

func (g *testSecretGetter) Get(context.Context, string, string) (*corev1.Secret, error) {
	return g.secret, nil
}

func TestNewValidation(t *testing.T) {
	k8sClient := kubefake.NewSimpleClientset()

	t.Run("invalid session ttl", func(t *testing.T) {
		_, err := New(Config{
			ConsoleConfig: config.MongoConsoleConfig{Enabled: true, SessionTTL: "invalid"},
			Kubernetes:    k8sClient,
			Logger:        zap.NewNop(),
		})
		if err == nil {
			t.Fatalf("expected error")
		}
	})

	t.Run("missing kubernetes client", func(t *testing.T) {
		_, err := New(Config{ConsoleConfig: config.MongoConsoleConfig{Enabled: true}})
		if err == nil {
			t.Fatalf("expected error")
		}
	})
}

func TestNewWarnsWhenSecretNameConfigMissing(t *testing.T) {
	core, logs := observer.New(zapcore.WarnLevel)
	_, err := New(Config{
		ConsoleConfig: config.MongoConsoleConfig{
			Enabled: true,
		},
		Kubernetes: kubefake.NewSimpleClientset(),
		Logger:     zap.New(core),
	})
	if err != nil {
		t.Fatal(err)
	}

	entries := logs.FilterMessage("mongo_console: no secret_name or secret_name_template configured; Open MongoDB will return 424 for all environments").All()
	if len(entries) != 1 {
		t.Fatalf("expected missing secret config warning once, got %d", len(entries))
	}
}

func TestCreateLaunchHandlerUsesSecretTemplateAndEnvironmentService(t *testing.T) {
	k8sClient := kubefake.NewSimpleClientset()
	deploymentName := mongoExpressInstanceName("kan-1733")
	namespace := "kan-1733-cms"
	serviceName := mongoExpressServiceName("kan-1733")

	if _, err := k8sClient.AppsV1().Deployments(namespace).Create(
		context.Background(),
		readyDeployment(namespace, deploymentName),
		metav1.CreateOptions{},
	); err != nil {
		t.Fatalf("create ready Deployment: %v", err)
	}
	if _, err := k8sClient.CoreV1().Services(namespace).Create(
		context.Background(),
		readyService(namespace, serviceName),
		metav1.CreateOptions{},
	); err != nil {
		t.Fatalf("create ready Service: %v", err)
	}

	h, err := New(Config{
		ConsoleConfig: config.MongoConsoleConfig{
			Enabled:           true,
			MongoPort:         27017,
			MongoDatabase:     "admin",
			SecretName:        "kan-1733-mongodb-credentials",
			SecretUserKey:     "username",
			SecretPasswordKey: "password",
			SessionTTL:        "1m",
			IdleTimeout:       "2m",
			CleanupInterval:   "5m",
			ReadinessTimeout:  "1s",
		},
		ListServices: func(envName string) []environment.Service {
			return []environment.Service{
				{
					Name:        "backend-mongodb",
					Kind:        environment.ServiceKindMongoDB,
					Namespace:   namespace,
					Environment: "kan-1733",
				},
			}
		},
		EnvironmentExists: func(name string) bool {
			return name == "kan-1733"
		},
		GetSecret: func(ns, name string) (*corev1.Secret, error) {
			if ns != namespace {
				t.Fatalf("unexpected secret namespace %s", ns)
			}
			if name != "kan-1733-mongodb-credentials" {
				t.Fatalf("unexpected secret name %s", name)
			}
			return &corev1.Secret{
				Data: map[string][]byte{
					"username": []byte("u"),
					"password": []byte("p"),
				},
			}, nil
		},
		Kubernetes: k8sClient,
		Logger:     zap.NewNop(),
	})
	if err != nil {
		t.Fatal(err)
	}

	request := httptest.NewRequest(http.MethodPost, "/api/admin/mongodb/console/kan-1733/launch", nil)
	recorder := httptest.NewRecorder()
	h.CreateLaunchHandler(recorder, request, "kan-1733")

	if recorder.Code != http.StatusCreated {
		t.Fatalf("expected %d, got %d", http.StatusCreated, recorder.Code)
	}

	var launchResp LaunchResponse
	if err := json.NewDecoder(recorder.Result().Body).Decode(&launchResp); err != nil {
		t.Fatal(err)
	}
	if launchResp.Environment != "kan-1733" {
		t.Fatalf("unexpected environment %q", launchResp.Environment)
	}
	if launchResp.Server != mongoExpressServiceName("kan-1733")+"."+namespace+".svc.cluster.local" {
		t.Fatalf("unexpected host %q", launchResp.Server)
	}
}

func TestCreateLaunchHandlerReturnsCreatedBeforeMongoExpressReady(t *testing.T) {
	k8sClient := kubefake.NewSimpleClientset()
	namespace := "dev-cms"

	h, err := New(Config{
		ConsoleConfig: config.MongoConsoleConfig{
			Enabled:           true,
			PodNamespace:      "admin-gateway",
			Image:             "mongo-express:1.0.2",
			MongoPort:         27017,
			MongoDatabase:     "admin",
			SecretName:        "backend-mongodb",
			SecretUserKey:     "username",
			SecretPasswordKey: "mongodb-root-password",
			DefaultUsername:   "root",
			SessionTTL:        "1m",
			IdleTimeout:       "2m",
			CleanupInterval:   "5m",
			ReadinessTimeout:  "1ns",
		},
		ListServices: func(envName string) []environment.Service {
			return []environment.Service{{
				Name:        "backend-mongodb",
				Kind:        environment.ServiceKindMongoDB,
				Namespace:   namespace,
				Environment: envName,
			}}
		},
		EnvironmentExists: func(name string) bool { return name == "dev-cms" },
		GetSecret: func(ns, name string) (*corev1.Secret, error) {
			if ns != namespace || name != "backend-mongodb" {
				t.Fatalf("unexpected secret lookup %s/%s", ns, name)
			}
			return &corev1.Secret{Data: map[string][]byte{
				"mongodb-root-password": []byte("secret"),
			}}, nil
		},
		Kubernetes: k8sClient,
		Logger:     zap.NewNop(),
	})
	if err != nil {
		t.Fatal(err)
	}

	request := httptest.NewRequest(http.MethodPost, "/api/admin/mongodb/console/dev-cms/launch", nil)
	recorder := httptest.NewRecorder()
	h.CreateLaunchHandler(recorder, request, "dev-cms")

	if recorder.Code != http.StatusCreated {
		t.Fatalf("expected %d, got %d: %s", http.StatusCreated, recorder.Code, recorder.Body.String())
	}
	if _, err := k8sClient.AppsV1().Deployments("admin-gateway").Get(context.Background(), mongoExpressInstanceName("dev-cms"), metav1.GetOptions{}); err != nil {
		t.Fatalf("expected mongo-express Deployment to be created: %v", err)
	}
}

func TestCreateLaunchHandlerUsesDefaultUsernameWithSecretBroker(t *testing.T) {
	k8sClient := kubefake.NewSimpleClientset()
	namespace := "kan-1733-cms"
	deploymentName := mongoExpressInstanceName("kan-1733")
	serviceName := mongoExpressServiceName("kan-1733")

	if _, err := k8sClient.AppsV1().Deployments(namespace).Create(
		context.Background(),
		readyDeployment(namespace, deploymentName),
		metav1.CreateOptions{},
	); err != nil {
		t.Fatalf("create ready Deployment: %v", err)
	}
	if _, err := k8sClient.CoreV1().Services(namespace).Create(
		context.Background(),
		readyService(namespace, serviceName),
		metav1.CreateOptions{},
	); err != nil {
		t.Fatalf("create ready Service: %v", err)
	}

	broker := secretbroker.New(secretbroker.Options{
		Providers: []secretbroker.Provider{
			secretbroker.NewKubernetesProviderWithGetter(&testSecretGetter{
				secret: &corev1.Secret{
					Data: map[string][]byte{
						"password": []byte("secret"),
					},
				},
			}),
		},
	})

	h, err := New(Config{
		ConsoleConfig: config.MongoConsoleConfig{
			Enabled:           true,
			MongoPort:         27017,
			MongoDatabase:     "admin",
			SecretName:        "kan-1733-mongodb-credentials",
			SecretUserKey:     "username",
			SecretPasswordKey: "password",
			DefaultUsername:   "root",
			SessionTTL:        "1m",
			IdleTimeout:       "2m",
			CleanupInterval:   "5m",
			ReadinessTimeout:  "1s",
		},
		ListServices: func(envName string) []environment.Service {
			return []environment.Service{
				{
					Name:        "backend-mongodb",
					Kind:        environment.ServiceKindMongoDB,
					Namespace:   namespace,
					Environment: "kan-1733",
				},
			}
		},
		EnvironmentExists: func(name string) bool {
			return name == "kan-1733"
		},
		SecretBroker: broker,
		Kubernetes:   k8sClient,
		Logger:       zap.NewNop(),
	})
	if err != nil {
		t.Fatal(err)
	}

	request := httptest.NewRequest(http.MethodPost, "/api/admin/mongodb/console/kan-1733/launch", nil)
	recorder := httptest.NewRecorder()
	h.CreateLaunchHandler(recorder, request, "kan-1733")

	if recorder.Code != http.StatusCreated {
		t.Fatalf("expected %d, got %d", http.StatusCreated, recorder.Code)
	}
}

func TestCreateLaunchHandlerNoMongoService(t *testing.T) {
	h, err := New(Config{
		ConsoleConfig: config.MongoConsoleConfig{
			Enabled:           true,
			SecretUserKey:     "username",
			SecretPasswordKey: "password",
		},
		ListServices: func(string) []environment.Service {
			return []environment.Service{}
		},
		GetSecret:  func(string, string) (*corev1.Secret, error) { return &corev1.Secret{}, nil },
		Kubernetes: kubefake.NewSimpleClientset(),
		Logger:     zap.NewNop(),
	})
	if err != nil {
		t.Fatal(err)
	}

	request := httptest.NewRequest(http.MethodPost, "/api/admin/mongodb/console/kan-1733/launch", nil)
	recorder := httptest.NewRecorder()
	h.CreateLaunchHandler(recorder, request, "kan-1733")
	if recorder.Code != http.StatusNotFound {
		t.Fatalf("expected %d, got %d", http.StatusNotFound, recorder.Code)
	}
}

func TestCreateLaunchHandlerMissingSecretConfigReturnsDependencyHint(t *testing.T) {
	namespace := "dev-cms"
	k8sClient := kubefake.NewSimpleClientset()
	h, err := New(Config{
		ConsoleConfig: config.MongoConsoleConfig{
			Enabled:           true,
			SecretUserKey:     "username",
			SecretPasswordKey: "password",
		},
		ListServices: func(string) []environment.Service {
			return []environment.Service{
				{
					Name:        "backend-mongodb",
					Kind:        environment.ServiceKindMongoDB,
					Namespace:   namespace,
					Environment: "dev-cms",
				},
			}
		},
		GetSecret: func(string, string) (*corev1.Secret, error) {
			t.Fatal("GetSecret should not be called without secret_name config")
			return nil, nil
		},
		Kubernetes: k8sClient,
		Logger:     zap.NewNop(),
	})
	if err != nil {
		t.Fatal(err)
	}

	request := httptest.NewRequest(http.MethodPost, "/api/admin/mongodb/console/dev-cms/launch", nil)
	recorder := httptest.NewRecorder()
	h.CreateLaunchHandler(recorder, request, "dev-cms")

	if recorder.Code != http.StatusFailedDependency {
		t.Fatalf("expected %d, got %d: %s", http.StatusFailedDependency, recorder.Code, recorder.Body.String())
	}

	var body struct {
		Error string `json:"error"`
		Hint  string `json:"hint"`
	}
	if err := json.NewDecoder(recorder.Result().Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if body.Error != "mongodb credentials not available" {
		t.Fatalf("unexpected error: %q", body.Error)
	}
	if !strings.Contains(body.Hint, "mongo_console.secret_name") {
		t.Fatalf("expected hint to mention mongo_console.secret_name, got %q", body.Hint)
	}

	deployments, err := k8sClient.AppsV1().Deployments(namespace).List(context.Background(), metav1.ListOptions{})
	if err != nil {
		t.Fatalf("list deployments: %v", err)
	}
	if len(deployments.Items) != 0 {
		t.Fatalf("expected no deployments created, got %d", len(deployments.Items))
	}
}

func TestCleanupInactiveInstance(t *testing.T) {
	k8sClient := kubefake.NewSimpleClientset()
	namespace := "kan-1733-cms"
	deploymentName := mongoExpressInstanceName("kan-1733")
	serviceName := mongoExpressServiceName("kan-1733")

	if _, err := k8sClient.AppsV1().Deployments(namespace).Create(
		context.Background(),
		readyDeployment(namespace, deploymentName),
		metav1.CreateOptions{},
	); err != nil {
		t.Fatalf("create ready Deployment: %v", err)
	}
	if _, err := k8sClient.CoreV1().Services(namespace).Create(
		context.Background(),
		readyService(namespace, serviceName),
		metav1.CreateOptions{},
	); err != nil {
		t.Fatalf("create ready Service: %v", err)
	}

	h, err := New(Config{
		ConsoleConfig: config.MongoConsoleConfig{
			Enabled:           true,
			IdleTimeout:       "1ms",
			SessionTTL:        "1m",
			SecretName:        "backend-mongodb-credentials",
			SecretUserKey:     "username",
			SecretPasswordKey: "password",
		},
		Kubernetes: k8sClient,
		Logger:     zap.NewNop(),
	})
	if err != nil {
		t.Fatal(err)
	}

	h.InstanceMu.Lock()
	h.Instances["kan-1733"] = &console.Instance{
		Environment: "kan-1733",
		Namespace:   namespace,
		Deployment:  deploymentName,
		Service:     serviceName,
		Host:        serviceName + "." + namespace + ".svc.cluster.local",
		Port:        mongoExpressServicePort,
		LastAccess:  time.Now().Add(-time.Hour),
	}
	h.InstanceMu.Unlock()

	h.cleanupInactive(context.Background())

	h.InstanceMu.Lock()
	_, exists := h.Instances["kan-1733"]
	h.InstanceMu.Unlock()
	if exists {
		t.Fatal("expected instance to be cleaned up")
	}

	_, err = k8sClient.AppsV1().Deployments(namespace).Get(context.Background(), deploymentName, metav1.GetOptions{})
	if err == nil {
		t.Fatal("expected deployment to be deleted")
	}
	_, err = k8sClient.CoreV1().Services(namespace).Get(context.Background(), serviceName, metav1.GetOptions{})
	if err == nil {
		t.Fatal("expected service to be deleted")
	}
}

func TestProxyHandlerRequiresToken(t *testing.T) {
	h, err := New(Config{
		ConsoleConfig: config.MongoConsoleConfig{Enabled: true},
		Kubernetes:    kubefake.NewSimpleClientset(),
		Logger:        zap.NewNop(),
	})
	if err != nil {
		t.Fatal(err)
	}

	request := httptest.NewRequest(http.MethodGet, "/api/admin/mongodb/console/kan-1733/proxy/", nil)
	recorder := httptest.NewRecorder()
	h.ProxyHandler(recorder, request, "kan-1733")
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("expected %d, got %d", http.StatusBadRequest, recorder.Code)
	}
}

func TestProxyHandlerTokenRequestSetsCookieAndRedirectsToCleanURL(t *testing.T) {
	var backendRequestPath string
	var backendQuery url.Values
	transportCalled := false

	defaultTransport := http.DefaultTransport
	http.DefaultTransport = roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		transportCalled = true
		backendRequestPath = req.URL.Path
		backendQuery = req.URL.Query()
		body := io.NopCloser(strings.NewReader(`body {}`))
		return &http.Response{
			StatusCode:    http.StatusOK,
			Status:        "200 OK",
			Header:        http.Header{},
			Body:          body,
			ContentLength: 7,
			Request:       req,
		}, nil
	})
	defer func() {
		http.DefaultTransport = defaultTransport
	}()

	namespace := "kan-1733-cms"
	instance := &console.Instance{
		Environment: "kan-1733",
		Namespace:   namespace,
		Deployment:  mongoExpressInstanceName("kan-1733"),
		Service:     mongoExpressServiceName("kan-1733"),
		Host:        mongoExpressServiceName("kan-1733") + "." + namespace + ".svc.cluster.local",
		Port:        mongoExpressServicePort,
		LastAccess:  time.Now().UTC(),
	}

	k8sClient := kubefake.NewSimpleClientset(
		readyDeployment(namespace, instance.Deployment),
		readyService(namespace, instance.Service),
	)
	h, err := New(Config{
		ConsoleConfig: config.MongoConsoleConfig{
			Enabled:           true,
			Image:             "mongo-express:1.0.2-20",
			MongoPort:         27017,
			SecretName:        "kan-1733-mongodb-credentials",
			SecretUserKey:     "username",
			SecretPasswordKey: "password",
		},
		Kubernetes: k8sClient,
		Logger:     zap.NewNop(),
	})
	if err != nil {
		t.Fatal(err)
	}
	h.SetInstance("kan-1733", instance)

	token := "test-token"
	if err := h.storeSession(context.Background(), token, session{
		Environment: "kan-1733",
		Host:        instance.Host,
		Port:        instance.Port,
		ExpiresAt:   time.Now().Add(time.Minute),
		LastAccess:  time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}

	bootstrapReq := httptest.NewRequest(http.MethodGet, "/api/admin/mongodb/console/kan-1733/proxy/?token="+url.QueryEscape(token), nil)
	bootstrapRec := httptest.NewRecorder()
	h.ProxyHandler(bootstrapRec, bootstrapReq, "kan-1733")
	if bootstrapRec.Code != http.StatusTemporaryRedirect {
		t.Fatalf("expected bootstrap status %d, got %d", http.StatusTemporaryRedirect, bootstrapRec.Code)
	}
	if location := bootstrapRec.Header().Get("Location"); location != "/api/admin/mongodb/console/kan-1733/proxy/" {
		t.Fatalf("expected clean redirect location, got %q", location)
	}
	cookies := bootstrapRec.Result().Cookies()
	if len(cookies) != 1 {
		t.Fatalf("expected one cookie, got %d", len(cookies))
	}
	cookie := cookies[0]
	if cookie.Name != mongoSessionCookie || cookie.Value != token {
		t.Fatalf("expected %s cookie with session token, got %s=%q", mongoSessionCookie, cookie.Name, cookie.Value)
	}
	if cookie.Path != "/api/admin/mongodb/console/kan-1733/proxy" {
		t.Fatalf("unexpected cookie path %q", cookie.Path)
	}
	if !cookie.HttpOnly || !cookie.Secure {
		t.Fatalf("expected secure httponly cookie, got %#v", cookie)
	}
	if transportCalled {
		t.Fatal("expected token bootstrap to redirect before proxying upstream")
	}

	assetReq := httptest.NewRequest(http.MethodGet, "/api/admin/mongodb/console/kan-1733/proxy/public/css/bootstrap.min.css", nil)
	assetReq.AddCookie(&http.Cookie{Name: mongoSessionCookie, Value: token})
	assetRec := httptest.NewRecorder()
	h.ProxyHandler(assetRec, assetReq, "kan-1733")
	if assetRec.Code != http.StatusOK {
		t.Fatalf("expected asset status %d, got %d", http.StatusOK, assetRec.Code)
	}
	expectedAssetPath := "/api/admin/mongodb/console/kan-1733/proxy/public/css/bootstrap.min.css"
	if backendRequestPath != expectedAssetPath {
		t.Fatalf("expected upstream asset path %q, got %q", expectedAssetPath, backendRequestPath)
	}
	if backendQuery.Get("token") != "" {
		t.Fatalf("gateway token should not be forwarded upstream")
	}
}

func TestProxyHandlerAllowsAssetRequestsAfterLaunchSession(t *testing.T) {
	var backendRequestPath string

	defaultTransport := http.DefaultTransport
	http.DefaultTransport = roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		backendRequestPath = req.URL.Path
		body := io.NopCloser(strings.NewReader(`body {}`))
		return &http.Response{
			StatusCode:    http.StatusOK,
			Status:        "200 OK",
			Header:        http.Header{},
			Body:          body,
			ContentLength: 7,
			Request:       req,
		}, nil
	})
	defer func() {
		http.DefaultTransport = defaultTransport
	}()

	namespace := "kan-1733-cms"
	instance := &console.Instance{
		Environment: "kan-1733",
		Namespace:   namespace,
		Deployment:  mongoExpressInstanceName("kan-1733"),
		Service:     mongoExpressServiceName("kan-1733"),
		Host:        mongoExpressServiceName("kan-1733") + "." + namespace + ".svc.cluster.local",
		Port:        mongoExpressServicePort,
		LastAccess:  time.Now().UTC(),
	}

	h, err := New(Config{
		ConsoleConfig: config.MongoConsoleConfig{
			Enabled: true,
			Image:   "mongo-express:1.0.2-20",
		},
		Kubernetes: kubefake.NewSimpleClientset(),
		Logger:     zap.NewNop(),
	})
	if err != nil {
		t.Fatal(err)
	}
	h.SetInstance("kan-1733", instance)

	assetReq := httptest.NewRequest(http.MethodGet, "/api/admin/mongodb/console/kan-1733/proxy/public/css/bootstrap.min.css", nil)
	assetRec := httptest.NewRecorder()
	h.ProxyHandler(assetRec, assetReq, "kan-1733")
	if assetRec.Code != http.StatusOK {
		t.Fatalf("expected asset status %d, got %d", http.StatusOK, assetRec.Code)
	}
	expectedAssetPath := "/api/admin/mongodb/console/kan-1733/proxy/public/css/bootstrap.min.css"
	if backendRequestPath != expectedAssetPath {
		t.Fatalf("expected upstream asset path %q, got %q", expectedAssetPath, backendRequestPath)
	}
}

func TestProxyHandlerRewritesMongoExpressExportPath(t *testing.T) {
	var backendRequestPath string
	var transportCalled bool

	defaultTransport := http.DefaultTransport
	http.DefaultTransport = roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		transportCalled = true
		backendRequestPath = req.URL.Path
		body := io.NopCloser(strings.NewReader(`body {}`))
		return &http.Response{
			StatusCode:    http.StatusOK,
			Status:        "200 OK",
			Header:        http.Header{},
			Body:          body,
			ContentLength: 7,
			Request:       req,
		}, nil
	})
	defer func() {
		http.DefaultTransport = defaultTransport
	}()

	namespace := "kan-1733-cms"
	instance := &console.Instance{
		Environment: "kan-1733",
		Namespace:   namespace,
		Deployment:  mongoExpressInstanceName("kan-1733"),
		Service:     mongoExpressServiceName("kan-1733"),
		Host:        mongoExpressServiceName("kan-1733") + "." + namespace + ".svc.cluster.local",
		Port:        mongoExpressServicePort,
		LastAccess:  time.Now().UTC(),
	}

	h, err := New(Config{
		ConsoleConfig: config.MongoConsoleConfig{
			Enabled: true,
			Image:   "mongo-express:1.0.2-20",
		},
		Kubernetes: kubefake.NewSimpleClientset(),
		Logger:     zap.NewNop(),
	})
	if err != nil {
		t.Fatal(err)
	}
	h.SetInstance("kan-1733", instance)
	exportReq := httptest.NewRequest(http.MethodGet, "/api/admin/mongodb/console/kan-1733/proxy/db/cms/export/log", nil)
	exportRec := httptest.NewRecorder()
	h.ProxyHandler(exportRec, exportReq, "kan-1733")
	if !transportCalled {
		t.Fatal("expected export request to be proxied to upstream")
	}
	expectedExportPath := "/api/admin/mongodb/console/kan-1733/proxy/db/cms/export/log"
	if backendRequestPath != expectedExportPath {
		t.Fatalf("expected upstream export path %q, got %q", expectedExportPath, backendRequestPath)
	}
	if exportRec.Code != http.StatusOK {
		t.Fatalf("expected status %d, got %d", http.StatusOK, exportRec.Code)
	}
}

func TestProxyHandlerMapsLegacyMongoProxyPathToCanonicalUpstreamBase(t *testing.T) {
	var backendRequestPath string

	defaultTransport := http.DefaultTransport
	http.DefaultTransport = roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		backendRequestPath = req.URL.Path
		body := io.NopCloser(strings.NewReader(`body {}`))
		return &http.Response{
			StatusCode:    http.StatusOK,
			Status:        "200 OK",
			Header:        http.Header{},
			Body:          body,
			ContentLength: 7,
			Request:       req,
		}, nil
	})
	defer func() {
		http.DefaultTransport = defaultTransport
	}()

	namespace := "kan-1733-cms"
	instance := &console.Instance{
		Environment: "kan-1733",
		Namespace:   namespace,
		Deployment:  mongoExpressInstanceName("kan-1733"),
		Service:     mongoExpressServiceName("kan-1733"),
		Host:        mongoExpressServiceName("kan-1733") + "." + namespace + ".svc.cluster.local",
		Port:        mongoExpressServicePort,
		LastAccess:  time.Now().UTC(),
	}

	h, err := New(Config{
		ConsoleConfig: config.MongoConsoleConfig{
			Enabled: true,
			Image:   "mongo-express:1.0.2-20",
		},
		Kubernetes: kubefake.NewSimpleClientset(),
		Logger:     zap.NewNop(),
	})
	if err != nil {
		t.Fatal(err)
	}
	h.SetInstance("kan-1733", instance)

	assetReq := httptest.NewRequest(http.MethodGet, "/proxy/mongodb/kan-1733/public/css/bootstrap.min.css", nil)
	assetRec := httptest.NewRecorder()
	h.ProxyHandler(assetRec, assetReq, "kan-1733")
	if assetRec.Code != http.StatusOK {
		t.Fatalf("expected asset status %d, got %d", http.StatusOK, assetRec.Code)
	}
	expectedAssetPath := "/api/admin/mongodb/console/kan-1733/proxy/public/css/bootstrap.min.css"
	if backendRequestPath != expectedAssetPath {
		t.Fatalf("expected upstream legacy asset path %q, got %q", expectedAssetPath, backendRequestPath)
	}
}

func TestProxyHandlerPreservesMongoExpressConfigScriptAndStripsPolicyHeaders(t *testing.T) {
	var receivedAcceptEncoding string

	expectedBody := `<!doctype html><script>var ME_SETTINGS = {"site":"mongo-express"}</script><body>ok</body>`

	defaultTransport := http.DefaultTransport
	http.DefaultTransport = roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		receivedAcceptEncoding = req.Header.Get("Accept-Encoding")
		header := http.Header{}
		header.Set("Content-Security-Policy", "default-src 'none'")
		header.Set("X-Frame-Options", "DENY")
		return &http.Response{
			StatusCode:    http.StatusOK,
			Status:        "200 OK",
			Header:        header,
			Body:          io.NopCloser(strings.NewReader(expectedBody)),
			ContentLength: int64(len(expectedBody)),
			Request:       req,
		}, nil
	})
	defer func() {
		http.DefaultTransport = defaultTransport
	}()

	namespace := "kan-1733-cms"
	instance := &console.Instance{
		Environment: "kan-1733",
		Namespace:   namespace,
		Deployment:  mongoExpressInstanceName("kan-1733"),
		Service:     mongoExpressServiceName("kan-1733"),
		Host:        mongoExpressServiceName("kan-1733") + "." + namespace + ".svc.cluster.local",
		Port:        mongoExpressServicePort,
		LastAccess:  time.Now().UTC(),
	}
	k8sClient := kubefake.NewSimpleClientset(
		readyDeployment(namespace, instance.Deployment),
		readyService(namespace, instance.Service),
	)

	h, err := New(Config{
		ConsoleConfig: config.MongoConsoleConfig{
			Enabled:           true,
			Image:             "mongo-express:1.0.2-20",
			ReadinessTimeout:  "5s",
			SecretUserKey:     "username",
			SecretPasswordKey: "password",
		},
		Kubernetes: k8sClient,
		Logger:     zap.NewNop(),
	})
	if err != nil {
		t.Fatal(err)
	}
	h.SetInstance("kan-1733", instance)

	if err := h.storeSession(context.Background(), "session-token", session{
		Environment: "kan-1733",
		Host:        instance.Host,
		Port:        instance.Port,
		ExpiresAt:   time.Now().Add(time.Minute),
		LastAccess:  time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}

	request := httptest.NewRequest(http.MethodGet, "/api/admin/mongodb/console/kan-1733/proxy/", nil)
	request.AddCookie(&http.Cookie{Name: mongoSessionCookie, Value: "session-token"})
	recorder := httptest.NewRecorder()
	h.ProxyHandler(recorder, request, "kan-1733")
	if recorder.Code != http.StatusOK {
		t.Fatalf("expected status %d, got %d; body=%q", http.StatusOK, recorder.Code, recorder.Body.String())
	}

	if receivedAcceptEncoding != "identity" {
		t.Fatalf("expected upstream Accept-Encoding %q, got %q", "identity", receivedAcceptEncoding)
	}
	if recorder.Header().Get("Content-Security-Policy") != "" {
		t.Fatalf("expected Content-Security-Policy to be stripped")
	}
	if recorder.Header().Get("Content-Security-Policy-Report-Only") != "" {
		t.Fatalf("expected Content-Security-Policy-Report-Only to be stripped")
	}
	if recorder.Header().Get("X-Frame-Options") != "" {
		t.Fatalf("expected X-Frame-Options to be stripped")
	}

	gotBody := recorder.Body.String()
	if !strings.Contains(gotBody, "var ME_SETTINGS") {
		t.Fatalf("expected ME_SETTINGS in proxied body, got %q", gotBody)
	}
}

func TestProxyHandlerTokenRequestWaitsForReadyInstance(t *testing.T) {
	transportCalled := false
	defaultTransport := http.DefaultTransport
	http.DefaultTransport = roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		transportCalled = true
		return &http.Response{
			StatusCode: http.StatusOK,
			Status:     "200 OK",
			Header:     http.Header{},
			Body:       io.NopCloser(strings.NewReader("ok")),
			Request:    req,
		}, nil
	})
	defer func() {
		http.DefaultTransport = defaultTransport
	}()

	namespace := "kan-1733-cms"
	instance := &console.Instance{
		Environment: "kan-1733",
		Namespace:   namespace,
		Deployment:  mongoExpressInstanceName("kan-1733"),
		Service:     mongoExpressServiceName("kan-1733"),
		Host:        mongoExpressServiceName("kan-1733") + "." + namespace + ".svc.cluster.local",
		Port:        mongoExpressServicePort,
		LastAccess:  time.Now().UTC(),
	}

	k8sClient := kubefake.NewSimpleClientset(&appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: instance.Deployment, Namespace: namespace},
		Status:     appsv1.DeploymentStatus{ReadyReplicas: 0},
	})
	h, err := New(Config{
		ConsoleConfig: config.MongoConsoleConfig{
			Enabled:           true,
			Image:             "mongo-express:1.0.2-20",
			MongoPort:         27017,
			SecretName:        "kan-1733-mongodb-credentials",
			SecretUserKey:     "username",
			SecretPasswordKey: "password",
			ReadinessTimeout:  "1ns",
		},
		Kubernetes: k8sClient,
		Logger:     zap.NewNop(),
	})
	if err != nil {
		t.Fatal(err)
	}
	h.SetInstance("kan-1733", instance)

	token := "test-token"
	if err := h.storeSession(context.Background(), token, session{
		Environment: "kan-1733",
		Host:        instance.Host,
		Port:        instance.Port,
		ExpiresAt:   time.Now().Add(time.Minute),
		LastAccess:  time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}

	request := httptest.NewRequest(http.MethodGet, "/api/admin/mongodb/console/kan-1733/proxy/?token="+url.QueryEscape(token), nil)
	recorder := httptest.NewRecorder()
	h.ProxyHandler(recorder, request, "kan-1733")
	if recorder.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected %d, got %d: %s", http.StatusServiceUnavailable, recorder.Code, recorder.Body.String())
	}
	if transportCalled {
		t.Fatal("expected proxy not to call upstream before mongo-express is ready")
	}
}

func TestEnsureInstanceResourcesSetsLegacyBasicAuthEnvVars(t *testing.T) {
	k8sClient := kubefake.NewSimpleClientset()
	namespace := "kan-1733-cms"
	instanceName := mongoExpressInstanceName("kan-1733")

	h, err := New(Config{
		ConsoleConfig: config.MongoConsoleConfig{
			Enabled:           true,
			Image:             "mongo-express:1.0.2-20",
			MongoPort:         27017,
			SecretName:        "kan-1733-mongodb-credentials",
			SecretUserKey:     "username",
			SecretPasswordKey: "password",
			ReadinessTimeout:  "30s",
		},
		Kubernetes: k8sClient,
		Logger:     zap.NewNop(),
	})
	if err != nil {
		t.Fatal(err)
	}

	instance := &console.Instance{
		Environment: "kan-1733",
		Namespace:   namespace,
		Deployment:  instanceName,
		Service:     mongoExpressServiceName("kan-1733"),
	}

	err = h.ensureInstanceResources(context.Background(), instance, "backend-mongodb."+namespace+".svc.cluster.local", "root", "secret", "admin")
	if err != nil {
		t.Fatalf("ensureInstanceResources: %v", err)
	}

	deployment, err := k8sClient.AppsV1().Deployments(namespace).Get(context.Background(), instanceName, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get Deployment: %v", err)
	}

	got, ok := envFromDeployment(deployment, "ME_CONFIG_BASICAUTH")
	if !ok || got != "false" {
		t.Fatalf("expected ME_CONFIG_BASICAUTH=false, got %q (ok=%v)", got, ok)
	}
	got, ok = envFromDeployment(deployment, "ME_CONFIG_BASICAUTH_ENABLED")
	if !ok || got != "false" {
		t.Fatalf("expected ME_CONFIG_BASICAUTH_ENABLED=false, got %q (ok=%v)", got, ok)
	}
	got, ok = envFromDeployment(deployment, "ME_CONFIG_BASICAUTH_USERNAME")
	if !ok || got != "" {
		t.Fatalf("expected ME_CONFIG_BASICAUTH_USERNAME=\"\", got %q (ok=%v)", got, ok)
	}
	got, ok = envFromDeployment(deployment, "ME_CONFIG_BASICAUTH_PASSWORD")
	if !ok || got != "" {
		t.Fatalf("expected ME_CONFIG_BASICAUTH_PASSWORD=\"\", got %q (ok=%v)", got, ok)
	}
	got, ok = envFromDeployment(deployment, "ME_CONFIG_SITE_BASEURL")
	if !ok || got != "/api/admin/mongodb/console/kan-1733/proxy/" {
		t.Fatalf("expected ME_CONFIG_SITE_BASEURL proxy path, got %q (ok=%v)", got, ok)
	}
	got, ok = envFromDeployment(deployment, "ME_CONFIG_MONGODB_ADMINUSERNAME")
	if !ok || got != "root" {
		t.Fatalf("expected ME_CONFIG_MONGODB_ADMINUSERNAME=root, got %q (ok=%v)", got, ok)
	}
	got, ok = envFromDeployment(deployment, "ME_CONFIG_MONGODB_ADMINPASSWORD")
	if !ok || got != "secret" {
		t.Fatalf("expected ME_CONFIG_MONGODB_ADMINPASSWORD=secret, got %q (ok=%v)", got, ok)
	}
	got, ok = envFromDeployment(deployment, "ME_CONFIG_MONGODB_URL")
	if !ok || got != "mongodb://root:secret@backend-mongodb.kan-1733-cms.svc.cluster.local:27017/admin?authSource=admin" {
		t.Fatalf("expected ME_CONFIG_MONGODB_URL to target backend-mongodb, got %q (ok=%v)", got, ok)
	}
	container := deployment.Spec.Template.Spec.Containers[0]
	if container.ReadinessProbe == nil || container.ReadinessProbe.HTTPGet == nil || container.ReadinessProbe.HTTPGet.Path != "/api/admin/mongodb/console/kan-1733/proxy/" {
		t.Fatalf("expected readiness probe to use mongo-express base URL, got %#v", container.ReadinessProbe)
	}
	if container.LivenessProbe == nil || container.LivenessProbe.HTTPGet == nil || container.LivenessProbe.HTTPGet.Path != "/api/admin/mongodb/console/kan-1733/proxy/" {
		t.Fatalf("expected liveness probe to use mongo-express base URL, got %#v", container.LivenessProbe)
	}

	if len(deployment.Spec.Template.Spec.Tolerations) != 1 {
		t.Fatalf("expected exactly 1 toleration, got %d", len(deployment.Spec.Template.Spec.Tolerations))
	}
	toleration := deployment.Spec.Template.Spec.Tolerations[0]
	if toleration.Key != "pool" || toleration.Operator != corev1.TolerationOpExists || toleration.Effect != corev1.TaintEffectNoSchedule {
		t.Fatalf("unexpected toleration: key=%q operator=%q effect=%q", toleration.Key, toleration.Operator, toleration.Effect)
	}
}

func TestEnsureInstanceResourcesUpdatesExistingDeploymentBaseURL(t *testing.T) {
	namespace := "kan-1733-cms"
	instanceName := mongoExpressInstanceName("kan-1733")
	labels := instanceLabels("kan-1733")
	replicas := int32(1)
	existingDeployment := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{
			Name:      instanceName,
			Namespace: namespace,
			Labels:    labels,
		},
		Spec: appsv1.DeploymentSpec{
			Replicas: &replicas,
			Selector: &metav1.LabelSelector{MatchLabels: labels},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: labels},
				Spec: corev1.PodSpec{
					Containers: []corev1.Container{{
						Name:  "mongo-express",
						Image: "mongo-express:old",
					}},
				},
			},
		},
	}

	k8sClient := kubefake.NewSimpleClientset(existingDeployment)
	h, err := New(Config{
		ConsoleConfig: config.MongoConsoleConfig{
			Enabled:           true,
			Image:             "mongo-express:1.0.2-20",
			MongoPort:         27017,
			SecretUserKey:     "username",
			SecretPasswordKey: "password",
		},
		Kubernetes: k8sClient,
		Logger:     zap.NewNop(),
	})
	if err != nil {
		t.Fatal(err)
	}

	instance := &console.Instance{
		Environment: "kan-1733",
		Namespace:   namespace,
		Deployment:  instanceName,
		Service:     mongoExpressServiceName("kan-1733"),
	}

	if err := h.ensureInstanceResources(context.Background(), instance, "backend-mongodb."+namespace+".svc.cluster.local", "root", "secret", "admin"); err != nil {
		t.Fatalf("ensureInstanceResources: %v", err)
	}

	deployment, err := k8sClient.AppsV1().Deployments(namespace).Get(context.Background(), instanceName, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get Deployment: %v", err)
	}
	got, ok := envFromDeployment(deployment, "ME_CONFIG_SITE_BASEURL")
	if !ok || got != "/api/admin/mongodb/console/kan-1733/proxy/" {
		t.Fatalf("expected updated ME_CONFIG_SITE_BASEURL proxy path, got %q (ok=%v)", got, ok)
	}
	got, ok = envFromDeployment(deployment, "ME_CONFIG_MONGODB_URL")
	if !ok || got != "mongodb://root:secret@backend-mongodb.kan-1733-cms.svc.cluster.local:27017/admin?authSource=admin" {
		t.Fatalf("expected updated ME_CONFIG_MONGODB_URL, got %q (ok=%v)", got, ok)
	}
}

func TestEnsureInstanceMissingSecretKeys(t *testing.T) {
	for _, tt := range []struct {
		name              string
		secretUserKey     string
		secretPasswordKey string
		wantErr           error
	}{
		{
			name:              "missing secret_user_key",
			secretUserKey:     "",
			secretPasswordKey: "password",
			wantErr:           errMissingSecretUserKey,
		},
		{
			name:              "missing secret_password_key",
			secretUserKey:     "username",
			secretPasswordKey: "",
			wantErr:           errMissingSecretPasswordKey,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			namespace := "kan-1733-cms"
			k8sClient := kubefake.NewSimpleClientset()

			h, err := New(Config{
				ConsoleConfig: config.MongoConsoleConfig{
					Enabled:           true,
					Image:             "mongo-express:1.0.2-20",
					MongoPort:         27017,
					SecretName:        "kan-1733-mongodb-credentials",
					SecretUserKey:     tt.secretUserKey,
					SecretPasswordKey: tt.secretPasswordKey,
				},
				ListServices: func(envName string) []environment.Service {
					return []environment.Service{
						{
							Name:        "backend-mongodb",
							Kind:        environment.ServiceKindMongoDB,
							Namespace:   namespace,
							Environment: "kan-1733",
						},
					}
				},
				GetSecret: func(ns, name string) (*corev1.Secret, error) {
					return &corev1.Secret{Data: map[string][]byte{"username": []byte("u"), "password": []byte("p")}}, nil
				},
				Kubernetes: k8sClient,
				Logger:     zap.NewNop(),
			})
			if err != nil {
				t.Fatal(err)
			}

			_, err = h.ensureInstance(context.Background(), "kan-1733", true)
			if err != tt.wantErr {
				t.Fatalf("expected error %v, got %v", tt.wantErr, err)
			}

			deployments, err := k8sClient.AppsV1().Deployments(namespace).List(context.Background(), metav1.ListOptions{})
			if err != nil {
				t.Fatalf("list deployments: %v", err)
			}
			if len(deployments.Items) != 0 {
				t.Fatalf("expected no deployments created, got %d", len(deployments.Items))
			}
			services, err := k8sClient.CoreV1().Services(namespace).List(context.Background(), metav1.ListOptions{})
			if err != nil {
				t.Fatalf("list services: %v", err)
			}
			if len(services.Items) != 0 {
				t.Fatalf("expected no services created, got %d", len(services.Items))
			}
		})
	}
}
