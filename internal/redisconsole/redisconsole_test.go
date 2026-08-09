package redisconsole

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
	"go.uber.org/zap"
	appsv1 "k8s.io/api/apps/v1"
	v1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	kubefake "k8s.io/client-go/kubernetes/fake"
)

type roundTripperFunc func(*http.Request) (*http.Response, error)

func (f roundTripperFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestCreateLaunchHandlerNoRedisService(t *testing.T) {
	k8sClient := kubefake.NewSimpleClientset()
	h, err := New(Config{
		ConsoleConfig: config.RedisConsoleConfig{
			Enabled:           true,
			SecretName:        "backend-redis",
			SecretPasswordKey: "redis-password",
		},
		ListServices: func(string) []environment.Service { return []environment.Service{} },
		Kubernetes:   k8sClient,
		Logger:       zap.NewNop(),
	})
	if err != nil {
		t.Fatal(err)
	}

	request := httptest.NewRequest(http.MethodPost, "/api/admin/redis/console/kan-1733/launch", nil)
	recorder := httptest.NewRecorder()
	h.CreateLaunchHandler(recorder, request, "kan-1733")

	if recorder.Code != http.StatusNotFound {
		t.Fatalf("expected %d, got %d", http.StatusNotFound, recorder.Code)
	}
}

func TestCreateLaunchHandlerUsesBitnamiRedisSecretDefaults(t *testing.T) {
	k8sClient := kubefake.NewSimpleClientset()
	h, err := New(Config{
		ConsoleConfig: config.RedisConsoleConfig{
			Enabled:      true,
			PodNamespace: "admin-gateway",
			Image:        "ghcr.io/joeferner/redis-commander:0.9.1",
		},
		ListServices: func(string) []environment.Service {
			return []environment.Service{{
				Name:      "redis-master",
				Namespace: "dev-cms",
				Kind:      environment.ServiceKindRedis,
			}}
		},
		GetSecret: func(namespace, name string) (*v1.Secret, error) {
			if namespace != "dev-cms" || name != "redis" {
				t.Fatalf("unexpected secret lookup %s/%s", namespace, name)
			}
			return &v1.Secret{Data: map[string][]byte{
				"redis-password": []byte("secret"),
			}}, nil
		},
		Kubernetes: k8sClient,
		Logger:     zap.NewNop(),
	})
	if err != nil {
		t.Fatal(err)
	}

	request := httptest.NewRequest(http.MethodPost, "/api/admin/redis/console/dev-cms/launch", nil)
	recorder := httptest.NewRecorder()
	h.CreateLaunchHandler(recorder, request, "dev-cms")

	if recorder.Code != http.StatusCreated {
		t.Fatalf("expected %d, got %d: %s", http.StatusCreated, recorder.Code, recorder.Body.String())
	}

	deployment, err := k8sClient.AppsV1().Deployments("admin-gateway").Get(context.Background(), instanceName("dev-cms"), metav1.GetOptions{})
	if err != nil {
		t.Fatalf("expected redis-commander Deployment to be created: %v", err)
	}
	if got := envVarValue(deployment, "REDIS_HOSTS"); got != "local:redis-master.dev-cms.svc.cluster.local:6379:0:secret" {
		t.Fatalf("REDIS_HOSTS = %q", got)
	}
}

func TestEnsureResourcesBuildsRedisHosts(t *testing.T) {
	k8sClient := kubefake.NewSimpleClientset()
	h, err := New(Config{
		ConsoleConfig: config.RedisConsoleConfig{
			Enabled: true,
		},
		Kubernetes: k8sClient,
		Logger:     zap.NewNop(),
	})
	if err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name       string
		password   string
		username   string
		wantHosts  string
		wantUser   string
		wantUserOK bool
	}{
		{
			name:      "password-only",
			password:  "pass",
			wantHosts: "local:redis.dev-cms.svc.cluster.local:6379:0:pass",
		},
		{
			name:       "user-pass",
			password:   "pass",
			username:   "redis-user",
			wantHosts:  "local:redis.dev-cms.svc.cluster.local:6379:0:pass",
			wantUser:   "redis-user",
			wantUserOK: true,
		},
		{
			name:      "no-credentials",
			wantHosts: "local:redis.dev-cms.svc.cluster.local:6379",
		},
	}

	for i, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			namespace := "kan-1733-cms"
			deploymentName := instanceName("kan-1733")
			if i > 0 {
				deploymentName = instanceName("kan-1733") + "-" + tc.name
			}
			inst := &console.Instance{
				Environment: "kan-1733",
				Namespace:   namespace,
				Deployment:  deploymentName,
				Service:     deploymentName,
			}

			if err := h.ensureResources(context.Background(), inst, "redis.dev-cms.svc.cluster.local", 6379, tc.password, tc.username); err != nil {
				t.Fatalf("ensureResources failed: %v", err)
			}

			dep, err := k8sClient.AppsV1().Deployments(namespace).Get(context.Background(), deploymentName, metav1.GetOptions{})
			if err != nil {
				t.Fatalf("get Deployment: %v", err)
			}
			if len(dep.Spec.Template.Spec.Containers) == 0 {
				t.Fatal("expected container in deployment")
			}

			gotHosts := envVarValue(dep, "REDIS_HOSTS")
			if gotHosts != tc.wantHosts {
				t.Fatalf("REDIS_HOSTS = %q, expected %q", gotHosts, tc.wantHosts)
			}
			if gotPrefix := envVarValue(dep, "URL_PREFIX"); gotPrefix != "/api/admin/redis/console/kan-1733/proxy" {
				t.Fatalf("URL_PREFIX = %q, expected redis-commander proxy prefix", gotPrefix)
			}
			container := dep.Spec.Template.Spec.Containers[0]
			if container.ReadinessProbe == nil || container.ReadinessProbe.HTTPGet == nil || container.ReadinessProbe.HTTPGet.Path != "/api/admin/redis/console/kan-1733/proxy/" {
				t.Fatalf("expected readiness probe to use redis-commander prefix path, got %#v", container.ReadinessProbe)
			}
			if gotTrustProxy := envVarValue(dep, "TRUST_PROXY"); gotTrustProxy != "true" {
				t.Fatalf("TRUST_PROXY = %q, expected true", gotTrustProxy)
			}

			gotUser, gotUserOK := envVarValueWithOk(dep, "REDIS_USERNAME")
			if gotUserOK != tc.wantUserOK {
				t.Fatalf("REDIS_USERNAME present = %v, expected %v", gotUserOK, tc.wantUserOK)
			}
			if gotUserOK && gotUser != tc.wantUser {
				t.Fatalf("REDIS_USERNAME = %q, expected %q", gotUser, tc.wantUser)
			}
			if !hasPoolToleration(dep.Spec.Template.Spec.Tolerations) {
				t.Fatalf("expected pool NoSchedule toleration")
			}
			if len(dep.Spec.Template.Spec.InitContainers) != 1 {
				t.Fatalf("expected one init container to copy bundled redis-commander config, got %d", len(dep.Spec.Template.Spec.InitContainers))
			}
			init := dep.Spec.Template.Spec.InitContainers[0]
			if init.Name != "copy-redis-commander-config" {
				t.Fatalf("unexpected init container %q", init.Name)
			}
			if len(init.VolumeMounts) != 1 || init.VolumeMounts[0].Name != "redis-commander-config" || init.VolumeMounts[0].MountPath != "/work/config" {
				t.Fatalf("unexpected init container volume mounts: %#v", init.VolumeMounts)
			}
		})
	}
}

func TestEnsureResourcesUpdatesExistingDeploymentPrefix(t *testing.T) {
	namespace := "kan-1733-cms"
	deploymentName := instanceName("kan-1733")
	labels := instanceLabels("kan-1733")
	replicas := int32(1)
	existingDeployment := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{
			Name:      deploymentName,
			Namespace: namespace,
			Labels:    labels,
		},
		Spec: appsv1.DeploymentSpec{
			Replicas: &replicas,
			Selector: &metav1.LabelSelector{MatchLabels: labels},
			Template: v1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: labels},
				Spec: v1.PodSpec{
					Containers: []v1.Container{{
						Name:  "redis-commander",
						Image: "redis-commander:old",
					}},
				},
			},
		},
	}

	k8sClient := kubefake.NewSimpleClientset(existingDeployment)
	h, err := New(Config{
		ConsoleConfig: config.RedisConsoleConfig{
			Enabled:           true,
			Image:             "ghcr.io/joeferner/redis-commander:0.9.1",
			ImagePullPolicy:   "IfNotPresent",
			PodNamespace:      namespace,
			RedisPort:         6379,
			SecretName:        "redis",
			SecretPasswordKey: "redis-password",
		},
		Kubernetes: k8sClient,
		Logger:     zap.NewNop(),
	})
	if err != nil {
		t.Fatal(err)
	}

	inst := &console.Instance{
		Environment: "kan-1733",
		Namespace:   namespace,
		Deployment:  deploymentName,
		Service:     deploymentName,
	}
	if err := h.ensureResources(context.Background(), inst, "redis.dev-cms.svc.cluster.local", 6379, "secret", ""); err != nil {
		t.Fatalf("ensureResources failed: %v", err)
	}

	dep, err := k8sClient.AppsV1().Deployments(namespace).Get(context.Background(), deploymentName, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get Deployment: %v", err)
	}
	if gotPrefix := envVarValue(dep, "URL_PREFIX"); gotPrefix != "/api/admin/redis/console/kan-1733/proxy" {
		t.Fatalf("URL_PREFIX = %q, expected redis-commander proxy prefix", gotPrefix)
	}
	container := dep.Spec.Template.Spec.Containers[0]
	if container.ReadinessProbe == nil || container.ReadinessProbe.HTTPGet == nil || container.ReadinessProbe.HTTPGet.Path != "/api/admin/redis/console/kan-1733/proxy/" {
		t.Fatalf("expected readiness probe to use redis-commander prefix path, got %#v", container.ReadinessProbe)
	}
	if dep.Spec.Template.Spec.Containers[0].Image != "ghcr.io/joeferner/redis-commander:0.9.1" {
		t.Fatalf("expected updated image, got %s", dep.Spec.Template.Spec.Containers[0].Image)
	}
}

func TestResolveCredentialsNamespaceIgnoresPodNamespace(t *testing.T) {
	h := &Handler{cfg: config.RedisConsoleConfig{PodNamespace: "admin-gateway"}}

	if got := h.resolveCredentialsNamespace("kan-1733-cms"); got != "kan-1733-cms" {
		t.Fatalf("resolveCredentialsNamespace = %q, expected service namespace", got)
	}
}

func TestGetCredentialsAllowsPasswordOnlySecret(t *testing.T) {
	h := &Handler{
		cfg: config.RedisConsoleConfig{
			SecretPasswordKey: "redis-password",
			SecretUsernameKey: "username",
		},
		getSecret: func(namespace, name string) (*v1.Secret, error) {
			if namespace != "kan-1733-cms" || name != "redis" {
				t.Fatalf("unexpected secret lookup %s/%s", namespace, name)
			}
			return &v1.Secret{Data: map[string][]byte{
				"redis-password": []byte("secret"),
			}}, nil
		},
	}

	password, username, err := h.getCredentials(context.Background(), "kan-1733", "kan-1733-cms", "redis")
	if err != nil {
		t.Fatalf("getCredentials failed: %v", err)
	}
	if password != "secret" {
		t.Fatalf("password = %q, expected secret", password)
	}
	if username != "" {
		t.Fatalf("username = %q, expected empty", username)
	}
}

func TestCreateLaunchResponseUsesSlashPath(t *testing.T) {
	k8sClient := kubefake.NewSimpleClientset(&appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{
			Name:      instanceName("kan-1733"),
			Namespace: "kan-1733-cms",
		},
		Status: appsv1.DeploymentStatus{
			ReadyReplicas: 1,
		},
	})
	h, err := New(Config{
		ConsoleConfig: config.RedisConsoleConfig{
			Enabled:           true,
			SecretName:        "backend-redis",
			SecretPasswordKey: "redis-password",
		},
		ListServices: func(_ string) []environment.Service {
			return []environment.Service{
				{
					Name:      "backend-redis",
					Namespace: "kan-1733-cms",
					Kind:      environment.ServiceKindRedis,
				},
			}
		},
		GetSecret: func(namespace, name string) (*v1.Secret, error) {
			if namespace != "kan-1733-cms" || name != "backend-redis" {
				t.Fatalf("unexpected secret lookup %s/%s", namespace, name)
			}
			return &v1.Secret{Data: map[string][]byte{
				"redis-password": []byte("secret"),
			}}, nil
		},
		Kubernetes: k8sClient,
		Logger:     zap.NewNop(),
	})
	if err != nil {
		t.Fatal(err)
	}

	request := httptest.NewRequest(http.MethodPost, "/api/admin/redis/console/kan-1733/launch", nil)
	recorder := httptest.NewRecorder()
	h.CreateLaunchHandler(recorder, request, "kan-1733")

	if recorder.Code != http.StatusCreated {
		t.Fatalf("expected %d, got %d", http.StatusCreated, recorder.Code)
	}

	var payload LaunchResponse
	if err := json.NewDecoder(recorder.Body).Decode(&payload); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if !strings.HasSuffix(payload.URL, "/proxy/?token=") {
		if !strings.Contains(payload.URL, "/proxy/?token=") {
			t.Fatalf("expected launch URL to include /proxy/?token=, got %q", payload.URL)
		}
	}
}

func TestCreateLaunchHandlerReturnsCreatedBeforeRedisCommanderReady(t *testing.T) {
	k8sClient := kubefake.NewSimpleClientset()
	h, err := New(Config{
		ConsoleConfig: config.RedisConsoleConfig{
			Enabled:           true,
			PodNamespace:      "admin-gateway",
			Image:             "ghcr.io/joeferner/redis-commander:0.9.1",
			SecretName:        "redis",
			SecretPasswordKey: "redis-password",
			ReadinessTimeout:  "1ns",
		},
		ListServices: func(_ string) []environment.Service {
			return []environment.Service{{
				Name:      "redis-master",
				Namespace: "dev-cms",
				Kind:      environment.ServiceKindRedis,
			}}
		},
		GetSecret: func(namespace, name string) (*v1.Secret, error) {
			if namespace != "dev-cms" || name != "redis" {
				t.Fatalf("unexpected secret lookup %s/%s", namespace, name)
			}
			return &v1.Secret{Data: map[string][]byte{
				"redis-password": []byte("secret"),
			}}, nil
		},
		Kubernetes: k8sClient,
		Logger:     zap.NewNop(),
	})
	if err != nil {
		t.Fatal(err)
	}

	request := httptest.NewRequest(http.MethodPost, "/api/admin/redis/console/dev-cms/launch", nil)
	recorder := httptest.NewRecorder()
	h.CreateLaunchHandler(recorder, request, "dev-cms")

	if recorder.Code != http.StatusCreated {
		t.Fatalf("expected %d, got %d: %s", http.StatusCreated, recorder.Code, recorder.Body.String())
	}
	if _, err := k8sClient.AppsV1().Deployments("admin-gateway").Get(context.Background(), instanceName("dev-cms"), metav1.GetOptions{}); err != nil {
		t.Fatalf("expected redis-commander Deployment to be created: %v", err)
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
		Deployment:  instanceName("kan-1733"),
		Service:     instanceName("kan-1733"),
		Host:        instanceName("kan-1733") + "." + namespace + ".svc.cluster.local",
		Port:        redisCommanderServicePort,
		LastAccess:  time.Now().UTC(),
	}

	k8sClient := kubefake.NewSimpleClientset(&appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: instance.Deployment, Namespace: namespace},
		Status:     appsv1.DeploymentStatus{ReadyReplicas: 0},
	})
	h, err := New(Config{
		ConsoleConfig: config.RedisConsoleConfig{
			Enabled:          true,
			ReadinessTimeout: "1ns",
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

	request := httptest.NewRequest(http.MethodGet, "/api/admin/redis/console/kan-1733/proxy/?token="+url.QueryEscape(token), nil)
	recorder := httptest.NewRecorder()
	h.ProxyHandler(recorder, request, "kan-1733")
	if recorder.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected %d, got %d: %s", http.StatusServiceUnavailable, recorder.Code, recorder.Body.String())
	}
	if transportCalled {
		t.Fatal("expected proxy not to call upstream before redis-commander is ready")
	}
}

func TestProxyHandlerTokenRequestSetsCookieAndRedirectsToCleanURL(t *testing.T) {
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

	namespace := "admin-gateway"
	instance := &console.Instance{
		Environment: "kan-1733",
		Namespace:   namespace,
		Deployment:  instanceName("kan-1733"),
		Service:     instanceName("kan-1733"),
		Host:        instanceName("kan-1733") + "." + namespace + ".svc.cluster.local",
		Port:        redisCommanderServicePort,
		LastAccess:  time.Now().UTC(),
	}

	k8sClient := kubefake.NewSimpleClientset(&appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: instance.Deployment, Namespace: namespace},
		Status:     appsv1.DeploymentStatus{ReadyReplicas: 1},
	})
	h, err := New(Config{
		ConsoleConfig: config.RedisConsoleConfig{
			Enabled:          true,
			ReadinessTimeout: "1s",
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

	request := httptest.NewRequest(http.MethodGet, "/api/admin/redis/console/kan-1733/proxy/?token="+url.QueryEscape(token), nil)
	recorder := httptest.NewRecorder()
	h.ProxyHandler(recorder, request, "kan-1733")

	if recorder.Code != http.StatusTemporaryRedirect {
		t.Fatalf("expected %d, got %d: %s", http.StatusTemporaryRedirect, recorder.Code, recorder.Body.String())
	}
	if location := recorder.Header().Get("Location"); location != "/api/admin/redis/console/kan-1733/proxy/" {
		t.Fatalf("expected clean redirect location, got %q", location)
	}
	cookies := recorder.Result().Cookies()
	cookie := findCookie(cookies, redisSessionCookie)
	if cookie == nil {
		t.Fatalf("expected %s cookie, got %#v", redisSessionCookie, cookies)
	}
	if cookie.Name != redisSessionCookie || cookie.Value != token {
		t.Fatalf("expected %s cookie with session token, got %s=%q", redisSessionCookie, cookie.Name, cookie.Value)
	}
	if cookie.Path != "/api/admin/redis/console/kan-1733/proxy" {
		t.Fatalf("unexpected cookie path %q", cookie.Path)
	}
	if !cookie.HttpOnly || !cookie.Secure {
		t.Fatalf("expected secure httponly cookie, got %#v", cookie)
	}
	scriptCookie := findCookie(cookies, redisSessionScriptCookie)
	if scriptCookie == nil {
		t.Fatalf("expected %s cookie, got %#v", redisSessionScriptCookie, cookies)
	}
	if scriptCookie.HttpOnly || !scriptCookie.Secure {
		t.Fatalf("expected secure script-readable cookie, got %#v", scriptCookie)
	}
	if transportCalled {
		t.Fatal("expected token bootstrap to redirect before proxying upstream")
	}
}

func TestProxyHandlerRequiresTokenWithoutActiveInstance(t *testing.T) {
	h, err := New(Config{
		ConsoleConfig: config.RedisConsoleConfig{Enabled: true},
		Kubernetes:    kubefake.NewSimpleClientset(),
		Logger:        zap.NewNop(),
	})
	if err != nil {
		t.Fatal(err)
	}

	request := httptest.NewRequest(http.MethodGet, "/api/admin/redis/console/kan-1733/proxy/", nil)
	recorder := httptest.NewRecorder()
	h.ProxyHandler(recorder, request, "kan-1733")
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("expected %d, got %d", http.StatusBadRequest, recorder.Code)
	}
	if !strings.Contains(recorder.Body.String(), "token is required") {
		t.Fatalf("expected token required, got %q", recorder.Body.String())
	}
}

func TestProxyHandlerRedirectsToSlashPath(t *testing.T) {
	h, err := New(Config{
		ConsoleConfig: config.RedisConsoleConfig{Enabled: true},
		Kubernetes:    kubefake.NewSimpleClientset(),
		Logger:        zap.NewNop(),
	})
	if err != nil {
		t.Fatal(err)
	}

	request := httptest.NewRequest(http.MethodGet, "/api/admin/redis/console/kan-1733/proxy?foo=bar", nil)
	recorder := httptest.NewRecorder()
	h.ProxyHandler(recorder, request, "kan-1733")

	if recorder.Code != http.StatusTemporaryRedirect {
		t.Fatalf("expected %d, got %d", http.StatusTemporaryRedirect, recorder.Code)
	}
	location := recorder.Header().Get("Location")
	if location != "/api/admin/redis/console/kan-1733/proxy/?foo=bar" {
		t.Fatalf("expected redirect location %q, got %q", "/api/admin/redis/console/kan-1733/proxy/?foo=bar", location)
	}
}

func TestProxyHandlerAllowsAssetRequestsAfterTokenlessInstanceSetup(t *testing.T) {
	var backendRequestPath string
	var backendQuery url.Values

	defaultTransport := http.DefaultTransport
	http.DefaultTransport = roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		backendRequestPath = req.URL.Path
		backendQuery = req.URL.Query()
		body := io.NopCloser(strings.NewReader("html"))
		return &http.Response{
			StatusCode:    http.StatusOK,
			Status:        "200 OK",
			Header:        http.Header{},
			Body:          body,
			ContentLength: 4,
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
		Deployment:  instanceName("kan-1733"),
		Service:     instanceName("kan-1733"),
		Host:        instanceName("kan-1733") + "." + namespace + ".svc.cluster.local",
		Port:        redisCommanderServicePort,
		LastAccess:  time.Now().UTC(),
	}
	h, err := New(Config{
		ConsoleConfig: config.RedisConsoleConfig{Enabled: true},
		Kubernetes:    kubefake.NewSimpleClientset(),
		Logger:        zap.NewNop(),
	})
	if err != nil {
		t.Fatal(err)
	}
	h.SetInstance("kan-1733", instance)

	assetReq := httptest.NewRequest(http.MethodGet, "/api/admin/redis/console/kan-1733/proxy/public/js/app.js", nil)
	assetRec := httptest.NewRecorder()
	h.ProxyHandler(assetRec, assetReq, "kan-1733")
	if assetRec.Code != http.StatusOK {
		t.Fatalf("expected %d, got %d", http.StatusOK, assetRec.Code)
	}
	if backendRequestPath != "/api/admin/redis/console/kan-1733/proxy/public/js/app.js" {
		t.Fatalf("expected redis-commander prefixed asset path, got %q", backendRequestPath)
	}
	if backendQuery.Get("token") != "" {
		t.Fatalf("gateway token should be stripped from upstream query")
	}
}

func TestProxyHandlerAcceptsRedisTokenHeader(t *testing.T) {
	var backendRequestPath string
	defaultTransport := http.DefaultTransport
	http.DefaultTransport = roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		backendRequestPath = req.URL.Path
		body := io.NopCloser(strings.NewReader(`{"ok":true}`))
		return &http.Response{
			StatusCode:    http.StatusOK,
			Status:        "200 OK",
			Header:        http.Header{},
			Body:          body,
			ContentLength: 11,
			Request:       req,
		}, nil
	})
	defer func() {
		http.DefaultTransport = defaultTransport
	}()

	namespace := "admin-gateway"
	instance := &console.Instance{
		Environment: "kan-1733",
		Namespace:   namespace,
		Deployment:  instanceName("kan-1733"),
		Service:     instanceName("kan-1733"),
		Host:        instanceName("kan-1733") + "." + namespace + ".svc.cluster.local",
		Port:        redisCommanderServicePort,
		LastAccess:  time.Now().UTC(),
	}
	k8sClient := kubefake.NewSimpleClientset(&appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: instance.Deployment, Namespace: namespace},
		Status:     appsv1.DeploymentStatus{ReadyReplicas: 1},
	})
	h, err := New(Config{
		ConsoleConfig: config.RedisConsoleConfig{Enabled: true},
		Kubernetes:    k8sClient,
		Logger:        zap.NewNop(),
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

	request := httptest.NewRequest(http.MethodGet, "/api/admin/redis/console/kan-1733/proxy/connections", nil)
	request.Header.Set("X-Redis-Token", token)
	recorder := httptest.NewRecorder()
	h.ProxyHandler(recorder, request, "kan-1733")

	if recorder.Code != http.StatusOK {
		t.Fatalf("expected %d, got %d: %s", http.StatusOK, recorder.Code, recorder.Body.String())
	}
	if backendRequestPath != "/api/admin/redis/console/kan-1733/proxy/connections" {
		t.Fatalf("expected redis-commander prefixed connections path, got %q", backendRequestPath)
	}
}

func TestProxyHandlerPreservesPrefixForRedisCommanderAPIRoutes(t *testing.T) {
	var backendRequestPath string
	defaultTransport := http.DefaultTransport
	http.DefaultTransport = roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		backendRequestPath = req.URL.Path
		body := io.NopCloser(strings.NewReader(`[{"label":"local"}]`))
		return &http.Response{
			StatusCode:    http.StatusOK,
			Status:        "200 OK",
			Header:        http.Header{"Content-Type": []string{"application/json"}},
			Body:          body,
			ContentLength: 19,
			Request:       req,
		}, nil
	})
	defer func() {
		http.DefaultTransport = defaultTransport
	}()

	namespace := "admin-gateway"
	instance := &console.Instance{
		Environment: "kan-1733",
		Namespace:   namespace,
		Deployment:  instanceName("kan-1733"),
		Service:     instanceName("kan-1733"),
		Host:        instanceName("kan-1733") + "." + namespace + ".svc.cluster.local",
		Port:        redisCommanderServicePort,
		LastAccess:  time.Now().UTC(),
	}
	k8sClient := kubefake.NewSimpleClientset(&appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: instance.Deployment, Namespace: namespace},
		Status:     appsv1.DeploymentStatus{ReadyReplicas: 1},
	})
	h, err := New(Config{
		ConsoleConfig: config.RedisConsoleConfig{Enabled: true},
		Kubernetes:    k8sClient,
		Logger:        zap.NewNop(),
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

	request := httptest.NewRequest(http.MethodGet, "/api/admin/redis/console/kan-1733/proxy/api/servers", nil)
	request.AddCookie(&http.Cookie{Name: redisSessionCookie, Value: token})
	recorder := httptest.NewRecorder()
	h.ProxyHandler(recorder, request, "kan-1733")

	if recorder.Code != http.StatusOK {
		t.Fatalf("expected %d, got %d: %s", http.StatusOK, recorder.Code, recorder.Body.String())
	}
	if backendRequestPath != "/api/admin/redis/console/kan-1733/proxy/api/servers" {
		t.Fatalf("expected redis-commander prefixed API path, got %q", backendRequestPath)
	}
}

func TestProxyHandlerNormalizesObservedNestedProxyPath(t *testing.T) {
	defaultTransport := http.DefaultTransport
	backendRequestPath := ""
	http.DefaultTransport = roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		backendRequestPath = req.URL.Path
		return &http.Response{
			StatusCode:    http.StatusOK,
			Status:        "200 OK",
			Header:        http.Header{"Content-Type": []string{"application/json"}},
			Body:          io.NopCloser(strings.NewReader(`[]`)),
			ContentLength: 2,
			Request:       req,
		}, nil
	})
	defer func() {
		http.DefaultTransport = defaultTransport
	}()

	namespace := "admin-gateway"
	instance := &console.Instance{
		Environment: "kan-1733",
		Namespace:   namespace,
		Deployment:  instanceName("kan-1733"),
		Service:     instanceName("kan-1733"),
		Host:        instanceName("kan-1733") + "." + namespace + ".svc.cluster.local",
		Port:        redisCommanderServicePort,
		LastAccess:  time.Now().UTC(),
	}
	k8sClient := kubefake.NewSimpleClientset(&appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: instance.Deployment, Namespace: namespace},
		Status:     appsv1.DeploymentStatus{ReadyReplicas: 1},
	})
	h, err := New(Config{
		ConsoleConfig: config.RedisConsoleConfig{Enabled: true},
		Kubernetes:    k8sClient,
		Logger:        zap.NewNop(),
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

	request := httptest.NewRequest(http.MethodGet, "/api/admin/redis/console/kan-1733/proxy/api/admin/redis/console/kan-1733/proxy/api/servers", nil)
	request.AddCookie(&http.Cookie{Name: redisSessionCookie, Value: token})
	recorder := httptest.NewRecorder()
	h.ProxyHandler(recorder, request, "kan-1733")

	if recorder.Code != http.StatusOK {
		t.Fatalf("expected %d, got %d: %s", http.StatusOK, recorder.Code, recorder.Body.String())
	}
	if backendRequestPath != "/api/admin/redis/console/kan-1733/proxy/api/servers" {
		t.Fatalf("expected nested prefixed path to collapse to one redis-commander prefix, got %q", backendRequestPath)
	}
}

func TestProxyHandlerRefreshesScriptCookieOnCleanURL(t *testing.T) {
	defaultTransport := http.DefaultTransport
	http.DefaultTransport = roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		body := io.NopCloser(strings.NewReader(`<html><head></head><body></body></html>`))
		return &http.Response{
			StatusCode:    http.StatusOK,
			Status:        "200 OK",
			Header:        http.Header{"Content-Type": []string{"text/html; charset=utf-8"}},
			Body:          body,
			ContentLength: 39,
			Request:       req,
		}, nil
	})
	defer func() {
		http.DefaultTransport = defaultTransport
	}()

	namespace := "admin-gateway"
	instance := &console.Instance{
		Environment: "kan-1733",
		Namespace:   namespace,
		Deployment:  instanceName("kan-1733"),
		Service:     instanceName("kan-1733"),
		Host:        instanceName("kan-1733") + "." + namespace + ".svc.cluster.local",
		Port:        redisCommanderServicePort,
		LastAccess:  time.Now().UTC(),
	}
	k8sClient := kubefake.NewSimpleClientset(&appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: instance.Deployment, Namespace: namespace},
		Status:     appsv1.DeploymentStatus{ReadyReplicas: 1},
	})
	h, err := New(Config{
		ConsoleConfig: config.RedisConsoleConfig{Enabled: true},
		Kubernetes:    k8sClient,
		Logger:        zap.NewNop(),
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

	request := httptest.NewRequest(http.MethodGet, "/api/admin/redis/console/kan-1733/proxy/", nil)
	request.AddCookie(&http.Cookie{Name: redisSessionCookie, Value: token})
	recorder := httptest.NewRecorder()
	h.ProxyHandler(recorder, request, "kan-1733")

	if recorder.Code != http.StatusOK {
		t.Fatalf("expected %d, got %d: %s", http.StatusOK, recorder.Code, recorder.Body.String())
	}
	if findCookie(recorder.Result().Cookies(), redisSessionScriptCookie) == nil {
		t.Fatalf("expected refreshed %s cookie, got %#v", redisSessionScriptCookie, recorder.Result().Cookies())
	}
	if !strings.Contains(recorder.Body.String(), "X-Redis-Token") {
		t.Fatalf("expected injected redis token script, got %s", recorder.Body.String())
	}
}

func TestRedisHTMLInjectsGatewayTokenHeaderScript(t *testing.T) {
	routePrefix := "/api/admin/redis/console/kan-1733/proxy"
	html := `<html><head><script src="/app.js"></script></head><body><a href="/api/servers">servers</a></body></html>`
	rewritten := string(rewriteRedisCommanderHTML(html, routePrefix))

	if !strings.Contains(rewritten, "X-Redis-Token") || !strings.Contains(rewritten, redisSessionScriptCookie) {
		t.Fatalf("expected redis gateway token script, got %s", rewritten)
	}
	if strings.Index(rewritten, "X-Redis-Token") > strings.Index(rewritten, `/app.js`) {
		t.Fatalf("expected redis gateway token script before app.js, got %s", rewritten)
	}
	for _, want := range []string{
		`src="/api/admin/redis/console/kan-1733/proxy/app.js"`,
		`href="/api/admin/redis/console/kan-1733/proxy/api/servers"`,
		`const routePrefix="/api/admin/redis/console/kan-1733/proxy"`,
	} {
		if !strings.Contains(rewritten, want) {
			t.Fatalf("expected rewritten redis HTML to contain %q, got %s", want, rewritten)
		}
	}
}

func envVarValue(deployment *appsv1.Deployment, name string) string {
	value, ok := envVarValueWithOk(deployment, name)
	if !ok {
		return ""
	}
	return value
}

func envVarValueWithOk(deployment *appsv1.Deployment, name string) (string, bool) {
	for _, env := range deployment.Spec.Template.Spec.Containers[0].Env {
		if env.Name == name {
			return env.Value, true
		}
	}
	return "", false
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

func findCookie(cookies []*http.Cookie, name string) *http.Cookie {
	for _, cookie := range cookies {
		if cookie.Name == name {
			return cookie
		}
	}
	return nil
}
