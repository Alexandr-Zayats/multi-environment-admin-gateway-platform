package mysqlconsole

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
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
	sessionstore "github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/session"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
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

type roundTripperFunc func(*http.Request) (*http.Response, error)

func (r roundTripperFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return r(req)
}

func TestNewValidation(t *testing.T) {
	t.Run("missing image", func(t *testing.T) {
		_, err := New(Config{
			ConsoleConfig: mysqlConfig(func(cfg *config.MySQLConsoleConfig) {
				cfg.Image = ""
			}),
			Kubernetes: kubefake.NewSimpleClientset(),
		})
		if err == nil || !strings.Contains(err.Error(), "mysql_console.image is required") {
			t.Fatalf("expected missing image error, got %v", err)
		}
	})

	t.Run("missing kubernetes", func(t *testing.T) {
		_, err := New(Config{ConsoleConfig: mysqlConfig()})
		if err == nil || !strings.Contains(err.Error(), "requires kubernetes client") {
			t.Fatalf("expected missing kubernetes error, got %v", err)
		}
	})

	t.Run("invalid session ttl", func(t *testing.T) {
		_, err := New(Config{
			ConsoleConfig: mysqlConfig(func(cfg *config.MySQLConsoleConfig) {
				cfg.SessionTTL = "invalid"
			}),
			Kubernetes: kubefake.NewSimpleClientset(),
		})
		if err == nil {
			t.Fatalf("expected error")
		}
	})

	t.Run("invalid secret name template", func(t *testing.T) {
		_, err := New(Config{
			ConsoleConfig: mysqlConfig(func(cfg *config.MySQLConsoleConfig) {
				cfg.SecretNameTemplate = "{{ .Unknown"
			}),
			Kubernetes: kubefake.NewSimpleClientset(),
		})
		if err == nil {
			t.Fatalf("expected error")
		}
	})
}

func TestNewWarnsWhenSecretNameConfigMissing(t *testing.T) {
	core, logs := observer.New(zapcore.WarnLevel)
	_, err := New(Config{
		ConsoleConfig: mysqlConfig(func(cfg *config.MySQLConsoleConfig) {
			cfg.SecretName = ""
			cfg.SecretNameTemplate = ""
		}),
		Kubernetes: kubefake.NewSimpleClientset(),
		Logger:     zap.New(core),
	})
	if err != nil {
		t.Fatal(err)
	}

	entries := logs.FilterMessage("mysql_console: no secret_name or secret_name_template configured; Open MySQL will return 424 for all environments").All()
	if len(entries) != 1 {
		t.Fatalf("expected missing secret config warning once, got %d", len(entries))
	}
}

func TestHandler_Launch_spawnsPhpMyAdminPod(t *testing.T) {
	k8sClient := readyFakeClient()
	h, err := New(Config{
		ConsoleConfig: mysqlConfig(func(cfg *config.MySQLConsoleConfig) {
			cfg.GatewayHost = "admin-gateway.dev.example.com"
		}),
		ListServices: mysqlServices,
		GetSecret: func(namespace, name string) (*v1.Secret, error) {
			if namespace != "kan-1733-cms" {
				t.Fatalf("unexpected credential namespace %s", namespace)
			}
			if name != "mysql" {
				t.Fatalf("unexpected secret name %s", name)
			}
			return mysqlSecret("cms", "secret"), nil
		},
		Kubernetes: k8sClient,
		Logger:     zap.NewNop(),
	})
	if err != nil {
		t.Fatal(err)
	}

	request := httptest.NewRequest(http.MethodPost, "/api/admin/mysql/console/kan-1733/launch", nil)
	recorder := httptest.NewRecorder()
	h.CreateLaunchHandler(recorder, request, "kan-1733")

	if recorder.Code != http.StatusCreated {
		t.Fatalf("expected %d, got %d: %s", http.StatusCreated, recorder.Code, recorder.Body.String())
	}

	deploymentName := phpMyAdminInstanceName("kan-1733")
	deployment, err := k8sClient.AppsV1().Deployments("admin-gateway").Get(context.Background(), deploymentName, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get Deployment: %v", err)
	}
	env := envMap(deployment)
	assertEnv(t, env, "PMA_AUTH_TYPE", "config")
	assertEnv(t, env, "PMA_HOST", "mysql.kan-1733-cms.svc.cluster.local")
	assertEnv(t, env, "PMA_PORT", "3306")
	assertEnv(t, env, "PMA_USER", "cms")
	assertEnv(t, env, "PMA_PASSWORD", "secret")
	assertEnv(t, env, "PMA_ABSOLUTE_URI", "https://admin-gateway.dev.example.com/api/admin/mysql/console/kan-1733/proxy/")
	assertEnv(t, env, "PMA_CONFIG_BASE64", env["PMA_USER_CONFIG_BASE64"])
	configPayload, err := base64.StdEncoding.DecodeString(env["PMA_USER_CONFIG_BASE64"])
	if err != nil {
		t.Fatalf("decode PMA_USER_CONFIG_BASE64: %v", err)
	}
	configText := string(configPayload)
	if !strings.HasPrefix(configText, "<?php\n") {
		t.Fatalf("expected phpMyAdmin user config to be executable PHP, got %s", configText)
	}
	if !strings.Contains(configText, "$server = 1;") {
		t.Fatalf("expected phpMyAdmin config to use explicit server index, got %s", configText)
	}
	if !strings.Contains(configText, "$cfg['blowfish_secret'] = getenv('PMA_BLOWFISH_SECRET') ?: ") {
		t.Fatalf("expected phpMyAdmin blowfish secret to come from env-backed secret, got %s", configText)
	}
	if !strings.Contains(configText, "$cfg['ServerDefault'] = $server;") {
		t.Fatalf("expected phpMyAdmin default server config, got %s", configText)
	}
	if !strings.Contains(configText, "$cfg['DefaultLang'] = 'en';") {
		t.Fatalf("expected phpMyAdmin default language to be English, got %s", configText)
	}
	if !strings.Contains(configText, "$cfg['Lang'] = 'en';") {
		t.Fatalf("expected phpMyAdmin language to be forced to English, got %s", configText)
	}
	if !strings.Contains(configText, "$cfg['Servers'][$server]['host'] = \"mysql.kan-1733-cms.svc.cluster.local\";") {
		t.Fatalf("expected phpMyAdmin config host, got %s", configText)
	}
	if !strings.Contains(configText, "$cfg['Servers'][$server]['port'] = \"3306\";") {
		t.Fatalf("expected phpMyAdmin config port, got %s", configText)
	}
	if !strings.Contains(configText, "$cfg['Servers'][$server]['auth_type'] = 'config';") {
		t.Fatalf("expected phpMyAdmin config auth_type, got %s", configText)
	}
	if !strings.Contains(configText, "$cfg['Servers'][$server]['user'] = \"cms\";") {
		t.Fatalf("expected phpMyAdmin config user, got %s", configText)
	}
	if !strings.Contains(configText, "$cfg['Servers'][$server]['password'] = \"secret\";") {
		t.Fatalf("expected phpMyAdmin config password, got %s", configText)
	}
	if !strings.Contains(configText, "$cfg['Servers'][$server]['AllowNoPassword'] = false;") {
		t.Fatalf("expected phpMyAdmin to reject empty-password fallback, got %s", configText)
	}
	if !strings.Contains(configText, "$cfg['Servers'][$server]['ssl'] = true;") {
		t.Fatalf("expected phpMyAdmin config ssl enabled, got %s", configText)
	}
	if !strings.Contains(configText, "$cfg['Servers'][$server]['ssl_verify'] = false;") {
		t.Fatalf("expected phpMyAdmin config ssl verification disabled for internal cert, got %s", configText)
	}
	if !strings.Contains(configText, "$cfg['Servers'][$server]['pmadb'] = \"phpmyadmin\";") {
		t.Fatalf("expected phpMyAdmin config storage database, got %s", configText)
	}
	if !strings.Contains(configText, "$cfg['Servers'][$server]['bookmarktable'] = 'pma__bookmark';") {
		t.Fatalf("expected phpMyAdmin bookmark table config, got %s", configText)
	}
	if !strings.Contains(configText, "$cfg['Servers'][$server]['export_templates'] = 'pma__export_templates';") {
		t.Fatalf("expected phpMyAdmin export templates table config, got %s", configText)
	}
	if !strings.Contains(configText, "$cfg['ForceSSL'] = false;") {
		t.Fatalf("expected phpMyAdmin ForceSSL config, got %s", configText)
	}
	if !strings.Contains(configText, "$cfg['PmaAbsoluteUri'] = \"https://admin-gateway.dev.example.com/api/admin/mysql/console/kan-1733/proxy/\";") {
		t.Fatalf("expected phpMyAdmin absolute URI, got %s", configText)
	}
	if !strings.Contains(configText, "ini_set('session.cookie_path', \"/api/admin/mysql/console/kan-1733/proxy/\");") {
		t.Fatalf("expected phpMyAdmin cookie path, got %s", configText)
	}
	if !strings.Contains(configText, "ini_set('session.cookie_samesite', 'Lax');") {
		t.Fatalf("expected phpMyAdmin cookie SameSite config, got %s", configText)
	}
	if got := env["PMA_USER_CONFIG_BASE64"]; got == "" {
		t.Fatal("expected PMA_USER_CONFIG_BASE64 to be set")
	}
	if got := env["PMA_BLOWFISH_SECRET"]; len(got) < 32 {
		t.Fatalf("expected stable phpMyAdmin blowfish env secret, got %q", got)
	}
	assertEnv(t, env, "HIDE_PHP_VERSION", "true")
	assertEnv(t, env, "UPLOAD_LIMIT", "0")

	sessionConfig, err := k8sClient.CoreV1().ConfigMaps("admin-gateway").Get(context.Background(), phpMyAdminSessionConfigMapName("kan-1733"), metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get phpMyAdmin session ConfigMap: %v", err)
	}
	sessionINI := sessionConfig.Data[phpMyAdminSessionINI]
	for _, want := range []string{
		"session.gc_maxlifetime = 1440",
		"session.cookie_lifetime = 1440",
		"session.cookie_path = \"/api/admin/mysql/console/kan-1733/proxy/\"",
		"session.cookie_samesite = \"Lax\"",
	} {
		if !strings.Contains(sessionINI, want) {
			t.Fatalf("expected session ini to contain %q, got %s", want, sessionINI)
		}
	}
	container := deployment.Spec.Template.Spec.Containers[0]
	if !hasVolumeMount(container.VolumeMounts, "phpmyadmin-session-config", "/usr/local/etc/php/conf.d/"+phpMyAdminSessionINI) {
		t.Fatalf("expected phpMyAdmin session config volume mount, got %#v", container.VolumeMounts)
	}
	if !hasConfigMapVolume(deployment.Spec.Template.Spec.Volumes, "phpmyadmin-session-config", phpMyAdminSessionConfigMapName("kan-1733")) {
		t.Fatalf("expected phpMyAdmin session config volume, got %#v", deployment.Spec.Template.Spec.Volumes)
	}
	if len(deployment.Spec.Template.Spec.InitContainers) != 1 {
		t.Fatalf("expected phpMyAdmin config storage init container, got %#v", deployment.Spec.Template.Spec.InitContainers)
	}
	initContainer := deployment.Spec.Template.Spec.InitContainers[0]
	if initContainer.Name != "prepare-phpmyadmin-storage" {
		t.Fatalf("unexpected init container name %q", initContainer.Name)
	}
	initEnv := envVarsToMap(initContainer.Env)
	assertEnv(t, initEnv, "PMA_HOST", "mysql.kan-1733-cms.svc.cluster.local")
	assertEnv(t, initEnv, "PMA_PORT", "3306")
	assertEnv(t, initEnv, "PMA_USER", "root")
	assertEnv(t, initEnv, "PMA_PASSWORD", "root-secret")
	assertEnv(t, initEnv, "PMA_APP_USER", "cms")
	assertEnv(t, initEnv, "PMA_CONTROL_DATABASE", "phpmyadmin")
	if len(initContainer.Command) != 3 || initContainer.Command[0] != "php" || initContainer.Command[1] != "-r" {
		t.Fatalf("expected php -r init command, got %#v", initContainer.Command)
	}
	if !strings.Contains(initContainer.Command[2], "create_tables.sql") {
		t.Fatalf("expected init command to import create_tables.sql, got %s", initContainer.Command[2])
	}
	if !strings.Contains(initContainer.Command[2], "GRANT SELECT, INSERT, UPDATE, DELETE") {
		t.Fatalf("expected init command to grant config storage access to app user, got %s", initContainer.Command[2])
	}
	if !strings.Contains(initContainer.Command[2], "continuing without phpMyAdmin config storage") {
		t.Fatalf("expected config storage init to be best-effort, got %s", initContainer.Command[2])
	}
	if strings.Contains(initContainer.Command[2], "exit(1)") {
		t.Fatalf("expected config storage init not to block phpMyAdmin startup, got %s", initContainer.Command[2])
	}

	if deployment.Spec.Template.Spec.Containers[0].Image != "phpmyadmin:5.2.3.1" {
		t.Fatalf("unexpected image %s", deployment.Spec.Template.Spec.Containers[0].Image)
	}

	service, err := k8sClient.CoreV1().Services("admin-gateway").Get(context.Background(), deploymentName, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get Service: %v", err)
	}
	if service.Spec.Ports[0].Port != phpMyAdminServicePort {
		t.Fatalf("unexpected service port %d", service.Spec.Ports[0].Port)
	}
	if service.Spec.SessionAffinity != v1.ServiceAffinityClientIP {
		t.Fatalf("expected phpMyAdmin service sticky sessions, got %s", service.Spec.SessionAffinity)
	}

	var payload LaunchResponse
	if err := json.NewDecoder(recorder.Result().Body).Decode(&payload); err != nil {
		t.Fatal(err)
	}
	if payload.Server != deploymentName+".admin-gateway.svc.cluster.local" {
		t.Fatalf("unexpected server %q", payload.Server)
	}
	if !strings.HasPrefix(payload.URL, "/api/admin/mysql/console/kan-1733/proxy/?token=") {
		t.Fatalf("unexpected launch url %q", payload.URL)
	}
}

func TestEnsureResourcesUpdatesExistingDeploymentConfig(t *testing.T) {
	namespace := "admin-gateway"
	instanceName := phpMyAdminInstanceName("kan-1733")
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
			Template: v1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: labels},
				Spec: v1.PodSpec{
					Containers: []v1.Container{{
						Name:  "phpmyadmin",
						Image: "phpmyadmin:old",
					}},
				},
			},
		},
	}
	existingService := &v1.Service{
		ObjectMeta: metav1.ObjectMeta{
			Name:      instanceName,
			Namespace: namespace,
			Labels:    map[string]string{"legacy": "true"},
		},
		Spec: v1.ServiceSpec{
			Type:            v1.ServiceTypeClusterIP,
			Selector:        map[string]string{"legacy": "true"},
			SessionAffinity: v1.ServiceAffinityNone,
			Ports: []v1.ServicePort{{
				Name: "legacy",
				Port: 8080,
			}},
		},
	}
	k8sClient := kubefake.NewSimpleClientset(existingDeployment, existingService)
	h, err := New(Config{
		ConsoleConfig: mysqlConfig(),
		Kubernetes:    k8sClient,
		Logger:        zap.NewNop(),
	})
	if err != nil {
		t.Fatal(err)
	}

	inst := &console.Instance{
		Environment: "kan-1733",
		Namespace:   namespace,
		Deployment:  instanceName,
		Service:     instanceName,
	}
	if err := h.ensureResources(context.Background(), inst, "mysql.kan-1733-cms.svc.cluster.local", 3306, mysqlCredentials{
		Username:        "cms",
		Password:        "secret",
		StorageUsername: "root",
		StoragePassword: "root-secret",
	}); err != nil {
		t.Fatalf("ensureResources: %v", err)
	}

	deployment, err := k8sClient.AppsV1().Deployments(namespace).Get(context.Background(), instanceName, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get Deployment: %v", err)
	}
	env := envMap(deployment)
	if env["PMA_CONFIG_BASE64"] != env["PMA_USER_CONFIG_BASE64"] {
		t.Fatalf("expected PMA_CONFIG_BASE64 and PMA_USER_CONFIG_BASE64 to match")
	}
	configPayload, err := base64.StdEncoding.DecodeString(env["PMA_USER_CONFIG_BASE64"])
	if err != nil {
		t.Fatalf("decode PMA_USER_CONFIG_BASE64: %v", err)
	}
	configText := string(configPayload)
	if !strings.HasPrefix(configText, "<?php\n") {
		t.Fatalf("expected updated phpMyAdmin user config to be executable PHP, got %s", configText)
	}
	if !strings.Contains(configText, "$cfg['Servers'][$server]['host'] = \"mysql.kan-1733-cms.svc.cluster.local\";") {
		t.Fatalf("expected updated phpMyAdmin config host, got %s", configText)
	}
	if !strings.Contains(configText, "$cfg['blowfish_secret'] = getenv('PMA_BLOWFISH_SECRET') ?: ") {
		t.Fatalf("expected updated phpMyAdmin blowfish secret to come from env-backed secret, got %s", configText)
	}
	if !strings.Contains(configText, "$cfg['ServerDefault'] = $server;") {
		t.Fatalf("expected updated phpMyAdmin default server config, got %s", configText)
	}
	if !strings.Contains(configText, "$cfg['Servers'][$server]['port'] = \"3306\";") {
		t.Fatalf("expected updated phpMyAdmin config port, got %s", configText)
	}
	if !strings.Contains(configText, "$cfg['Servers'][$server]['auth_type'] = 'config';") {
		t.Fatalf("expected updated phpMyAdmin config auth_type, got %s", configText)
	}
	if !strings.Contains(configText, "$cfg['Servers'][$server]['user'] = \"cms\";") {
		t.Fatalf("expected updated phpMyAdmin config user, got %s", configText)
	}
	if !strings.Contains(configText, "$cfg['Servers'][$server]['password'] = \"secret\";") {
		t.Fatalf("expected updated phpMyAdmin config password, got %s", configText)
	}
	if !strings.Contains(configText, "$cfg['Servers'][$server]['AllowNoPassword'] = false;") {
		t.Fatalf("expected updated phpMyAdmin to reject empty-password fallback, got %s", configText)
	}
	if !strings.Contains(configText, "$cfg['Servers'][$server]['ssl'] = true;") {
		t.Fatalf("expected updated phpMyAdmin config ssl enabled, got %s", configText)
	}
	if !strings.Contains(configText, "$cfg['Servers'][$server]['ssl_verify'] = false;") {
		t.Fatalf("expected updated phpMyAdmin config ssl verification disabled for internal cert, got %s", configText)
	}
	if !strings.Contains(configText, "$cfg['Servers'][$server]['pmadb'] = \"phpmyadmin\";") {
		t.Fatalf("expected updated phpMyAdmin config storage database, got %s", configText)
	}
	if deployment.Spec.Template.Spec.Containers[0].Image != "phpmyadmin:5.2.3.1" {
		t.Fatalf("expected updated image, got %s", deployment.Spec.Template.Spec.Containers[0].Image)
	}
	sessionConfig, err := k8sClient.CoreV1().ConfigMaps(namespace).Get(context.Background(), phpMyAdminSessionConfigMapName("kan-1733"), metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get updated phpMyAdmin session ConfigMap: %v", err)
	}
	if !strings.Contains(sessionConfig.Data[phpMyAdminSessionINI], "session.gc_maxlifetime = 1440") {
		t.Fatalf("expected updated session ini, got %#v", sessionConfig.Data)
	}
	if got := env["PMA_BLOWFISH_SECRET"]; len(got) < 32 {
		t.Fatalf("expected updated phpMyAdmin blowfish env secret, got %q", got)
	}
	service, err := k8sClient.CoreV1().Services(namespace).Get(context.Background(), instanceName, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get updated Service: %v", err)
	}
	if service.Spec.SessionAffinity != v1.ServiceAffinityClientIP {
		t.Fatalf("expected updated Service sticky sessions, got %s", service.Spec.SessionAffinity)
	}
	if service.Spec.Selector["admin-gateway.io/component"] != "mysql-console" {
		t.Fatalf("expected updated Service selector, got %#v", service.Spec.Selector)
	}
	if service.Spec.Ports[0].Port != phpMyAdminServicePort {
		t.Fatalf("expected updated Service port %d, got %d", phpMyAdminServicePort, service.Spec.Ports[0].Port)
	}
}

func TestHandler_Launch_deprecatedProxiedFieldsIgnored(t *testing.T) {
	k8sClient := readyFakeClient()
	h, err := New(Config{
		ConsoleConfig: mysqlConfig(func(cfg *config.MySQLConsoleConfig) {
			cfg.PhpMyAdminService = "legacy-phpmyadmin"
			cfg.PhpMyAdminNamespace = "legacy"
			cfg.PhpMyAdminPort = 8080
		}),
		ListServices: mysqlServices,
		GetSecret:    func(string, string) (*v1.Secret, error) { return mysqlSecret("cms", "secret"), nil },
		Kubernetes:   k8sClient,
		Logger:       zap.NewNop(),
	})
	if err != nil {
		t.Fatal(err)
	}

	request := httptest.NewRequest(http.MethodPost, "/api/admin/mysql/console/kan-1733/launch", nil)
	recorder := httptest.NewRecorder()
	h.CreateLaunchHandler(recorder, request, "kan-1733")
	if recorder.Code != http.StatusCreated {
		t.Fatalf("expected %d, got %d: %s", http.StatusCreated, recorder.Code, recorder.Body.String())
	}

	deploymentName := phpMyAdminInstanceName("kan-1733")
	deployment, err := k8sClient.AppsV1().Deployments("admin-gateway").Get(context.Background(), deploymentName, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get Deployment: %v", err)
	}
	assertEnv(t, envMap(deployment), "PMA_HOST", "mysql.kan-1733-cms.svc.cluster.local")
}

func TestCreateLaunchHandlerNoCredentials(t *testing.T) {
	h, err := New(Config{
		ConsoleConfig: mysqlConfig(),
		ListServices:  mysqlServices,
		GetSecret: func(string, string) (*v1.Secret, error) {
			return &v1.Secret{Data: map[string][]byte{"username": []byte("u")}}, nil
		},
		Kubernetes: kubefake.NewSimpleClientset(),
		Logger:     zap.NewNop(),
	})
	if err != nil {
		t.Fatal(err)
	}

	request := httptest.NewRequest(http.MethodPost, "/api/admin/mysql/console/kan-1733/launch", nil)
	recorder := httptest.NewRecorder()
	h.CreateLaunchHandler(recorder, request, "kan-1733")

	if recorder.Code != http.StatusFailedDependency {
		t.Fatalf("expected %d, got %d", http.StatusFailedDependency, recorder.Code)
	}

	var body struct {
		Error string `json:"error"`
		Hint  string `json:"hint"`
	}
	if err := json.NewDecoder(recorder.Result().Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if body.Error != "mysql credentials not available" {
		t.Fatalf("unexpected error: %q", body.Error)
	}
	if !strings.Contains(body.Hint, "mysql_console.secret_name") {
		t.Fatalf("expected hint to mention mysql_console.secret_name, got %q", body.Hint)
	}
}

func TestCreateLaunchHandlerMissingSecretConfigReturnsDependencyHint(t *testing.T) {
	k8sClient := kubefake.NewSimpleClientset()
	h, err := New(Config{
		ConsoleConfig: mysqlConfig(func(cfg *config.MySQLConsoleConfig) {
			cfg.SecretName = ""
			cfg.SecretNameTemplate = ""
		}),
		ListServices: func(string) []environment.Service {
			t.Fatal("ListServices should not be called without secret_name config")
			return nil
		},
		GetSecret:  func(string, string) (*v1.Secret, error) { return mysqlSecret("cms", "secret"), nil },
		Kubernetes: k8sClient,
		Logger:     zap.NewNop(),
	})
	if err != nil {
		t.Fatal(err)
	}

	request := httptest.NewRequest(http.MethodPost, "/api/admin/mysql/console/dev-cms/launch", nil)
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
	if body.Error != "mysql credentials not available" {
		t.Fatalf("unexpected error: %q", body.Error)
	}
	if !strings.Contains(body.Hint, "mysql_console.secret_name") {
		t.Fatalf("expected hint to mention mysql_console.secret_name, got %q", body.Hint)
	}

	deployments, err := k8sClient.AppsV1().Deployments("admin-gateway").List(context.Background(), metav1.ListOptions{})
	if err != nil {
		t.Fatalf("list deployments: %v", err)
	}
	if len(deployments.Items) != 0 {
		t.Fatalf("expected no deployments created, got %d", len(deployments.Items))
	}
}

func TestCreateLaunchHandlerNoMysqlService(t *testing.T) {
	h, err := New(Config{
		ConsoleConfig: mysqlConfig(),
		ListServices:  func(string) []environment.Service { return nil },
		GetSecret:     func(string, string) (*v1.Secret, error) { return mysqlSecret("cms", "secret"), nil },
		Kubernetes:    kubefake.NewSimpleClientset(),
		Logger:        zap.NewNop(),
	})
	if err != nil {
		t.Fatal(err)
	}

	request := httptest.NewRequest(http.MethodPost, "/api/admin/mysql/console/kan-1733/launch", nil)
	recorder := httptest.NewRecorder()
	h.CreateLaunchHandler(recorder, request, "kan-1733")

	if recorder.Code != http.StatusNotFound {
		t.Fatalf("expected %d, got %d", http.StatusNotFound, recorder.Code)
	}
}

func TestGetCredentialsUsesDefaultUsernameWithSecretBroker(t *testing.T) {
	broker := secretbroker.New(secretbroker.Options{
		Providers: []secretbroker.Provider{
			secretbroker.NewKubernetesProviderWithGetter(&testSecretGetter{
				secret: &v1.Secret{
					Data: map[string][]byte{
						"password": []byte("p"),
					},
				},
			}),
		},
	})

	h, err := New(Config{
		ConsoleConfig: mysqlConfig(func(cfg *config.MySQLConsoleConfig) {
			cfg.DefaultUsername = "root"
		}),
		ListServices: mysqlServices,
		SecretBroker: broker,
		Kubernetes:   kubefake.NewSimpleClientset(),
		Logger:       zap.NewNop(),
	})
	if err != nil {
		t.Fatal(err)
	}

	credentials, err := h.readCredentials(context.Background(), "kan-1733", "kan-1733-cms", "mysql")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if credentials.Username != "root" {
		t.Fatalf("expected user %q, got %q", "root", credentials.Username)
	}
	if credentials.Password != "p" {
		t.Fatalf("expected password %q, got %q", "p", credentials.Password)
	}
}

func TestProxyHandlerRequiresToken(t *testing.T) {
	h, err := New(Config{
		ConsoleConfig: mysqlConfig(),
		Kubernetes:    kubefake.NewSimpleClientset(),
		Logger:        zap.NewNop(),
	})
	if err != nil {
		t.Fatal(err)
	}

	request := httptest.NewRequest(http.MethodGet, "/api/admin/mysql/console/kan-1733/proxy/", nil)
	recorder := httptest.NewRecorder()
	h.ProxyHandler(recorder, request, "kan-1733")

	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("expected %d, got %d", http.StatusBadRequest, recorder.Code)
	}
}

func TestProxyHandlerAllowsBaseProxyPathWithoutTrailingSlash(t *testing.T) {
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
			ContentLength: 8,
			Request:       req,
		}, nil
	})
	defer func() {
		http.DefaultTransport = defaultTransport
	}()

	h, err := New(Config{
		ConsoleConfig: mysqlConfig(),
		Kubernetes:    kubefake.NewSimpleClientset(),
		Logger:        zap.NewNop(),
	})
	if err != nil {
		t.Fatal(err)
	}
	h.SetInstance("kan-1733", &console.Instance{
		Environment: "kan-1733",
		Host:        "admin-gateway-mysql-kan-1733.admin-gateway.svc.cluster.local",
		Port:        80,
	})

	request := httptest.NewRequest(http.MethodGet, "/api/admin/mysql/console/kan-1733/proxy", nil)
	recorder := httptest.NewRecorder()
	h.ProxyHandler(recorder, request, "kan-1733")

	if recorder.Code != http.StatusOK {
		t.Fatalf("expected %d, got %d", http.StatusOK, recorder.Code)
	}
	if backendRequestPath != "/" {
		t.Fatalf("expected rewritten backend path '/', got %q", backendRequestPath)
	}
}

func TestProxyHandlerAllowsBaseProxyPathWithoutTrailingSlashWithToken(t *testing.T) {
	transportCalled := false

	defaultTransport := http.DefaultTransport
	http.DefaultTransport = roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		transportCalled = true
		body := io.NopCloser(strings.NewReader(`{"ok":true}`))
		return &http.Response{
			StatusCode:    http.StatusOK,
			Status:        "200 OK",
			Header:        http.Header{},
			Body:          body,
			ContentLength: 8,
			Request:       req,
		}, nil
	})
	defer func() {
		http.DefaultTransport = defaultTransport
	}()

	k8sClient := readyFakeClient()
	h, err := New(Config{
		ConsoleConfig: mysqlConfig(),
		ListServices:  mysqlServices,
		GetSecret:     func(string, string) (*v1.Secret, error) { return mysqlSecret("cms", "secret"), nil },
		Kubernetes:    k8sClient,
		Logger:        zap.NewNop(),
	})
	if err != nil {
		t.Fatal(err)
	}
	token := storeTestSession(t, h, "kan-1733")
	request := httptest.NewRequest(http.MethodGet, "/api/admin/mysql/console/kan-1733/proxy?token="+url.QueryEscape(token), nil)
	recorder := httptest.NewRecorder()
	h.ProxyHandler(recorder, request, "kan-1733")

	if recorder.Code != http.StatusTemporaryRedirect {
		t.Fatalf("expected %d, got %d", http.StatusTemporaryRedirect, recorder.Code)
	}
	if location := recorder.Header().Get("Location"); location != "/api/admin/mysql/console/kan-1733/proxy/" {
		t.Fatalf("expected clean redirect location, got %q", location)
	}
	cookies := recorder.Result().Cookies()
	if len(cookies) != 1 {
		t.Fatalf("expected one cookie, got %d", len(cookies))
	}
	cookie := cookies[0]
	if cookie.Name != mysqlSessionCookie || cookie.Value != token {
		t.Fatalf("expected %s cookie with session token, got %s=%q", mysqlSessionCookie, cookie.Name, cookie.Value)
	}
	if cookie.Path != "/api/admin/mysql/console/kan-1733/proxy/" {
		t.Fatalf("unexpected cookie path %q", cookie.Path)
	}
	if !cookie.HttpOnly || !cookie.Secure {
		t.Fatalf("expected secure httponly cookie, got %#v", cookie)
	}
	if transportCalled {
		t.Fatal("expected launch token bootstrap to redirect before proxying upstream")
	}
}

func TestProxyHandlerRewritesPathAndStripsToken(t *testing.T) {
	var backendRequestPath string
	var backendQuery url.Values

	defaultTransport := http.DefaultTransport
	http.DefaultTransport = roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		backendRequestPath = req.URL.Path
		backendQuery = req.URL.Query()
		body := io.NopCloser(strings.NewReader(`{"ok":true}`))
		return &http.Response{
			StatusCode:    http.StatusOK,
			Status:        "200 OK",
			Header:        http.Header{},
			Body:          body,
			ContentLength: 8,
			Request:       req,
		}, nil
	})
	defer func() {
		http.DefaultTransport = defaultTransport
	}()

	k8sClient := readyFakeClient()
	h, err := New(Config{
		ConsoleConfig: mysqlConfig(),
		ListServices:  mysqlServices,
		GetSecret:     func(string, string) (*v1.Secret, error) { return mysqlSecret("cms", "secret"), nil },
		Kubernetes:    k8sClient,
		Logger:        zap.NewNop(),
	})
	if err != nil {
		t.Fatal(err)
	}

	token := storeTestSession(t, h, "kan-1733")
	proxyReq := httptest.NewRequest(http.MethodGet, "/api/admin/mysql/console/kan-1733/proxy/ajax?token="+url.QueryEscape(token), nil)
	proxyRec := httptest.NewRecorder()
	h.ProxyHandler(proxyRec, proxyReq, "kan-1733")
	if proxyRec.Code != http.StatusTemporaryRedirect {
		t.Fatalf("expected proxy status %d, got %d", http.StatusTemporaryRedirect, proxyRec.Code)
	}
	if location := proxyRec.Header().Get("Location"); location != "/api/admin/mysql/console/kan-1733/proxy/ajax" {
		t.Fatalf("expected clean ajax redirect location, got %q", location)
	}
	if backendRequestPath != "" {
		t.Fatalf("expected launch token bootstrap not to proxy upstream, got path %q query %#v", backendRequestPath, backendQuery)
	}
}

func TestProxyHandlerAllowsAssetRequestsAfterLaunchSession(t *testing.T) {
	var backendRequestPath string
	var backendQuery url.Values

	defaultTransport := http.DefaultTransport
	http.DefaultTransport = roundTripperFunc(func(req *http.Request) (*http.Response, error) {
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

	k8sClient := readyFakeClient()
	h, err := New(Config{
		ConsoleConfig: mysqlConfig(),
		ListServices:  mysqlServices,
		GetSecret:     func(string, string) (*v1.Secret, error) { return mysqlSecret("cms", "secret"), nil },
		Kubernetes:    k8sClient,
		Logger:        zap.NewNop(),
	})
	if err != nil {
		t.Fatal(err)
	}

	token := storeTestSession(t, h, "kan-1733")
	bootstrapReq := httptest.NewRequest(http.MethodGet, "/api/admin/mysql/console/kan-1733/proxy/?token="+url.QueryEscape(token), nil)
	bootstrapRec := httptest.NewRecorder()
	h.ProxyHandler(bootstrapRec, bootstrapReq, "kan-1733")
	if bootstrapRec.Code != http.StatusTemporaryRedirect {
		t.Fatalf("expected bootstrap status %d, got %d", http.StatusTemporaryRedirect, bootstrapRec.Code)
	}

	assetReq := httptest.NewRequest(http.MethodGet, "/api/admin/mysql/console/kan-1733/proxy/themes/pmahomme/css/theme.css?v=5.2.3", nil)
	assetReq.AddCookie(&http.Cookie{Name: mysqlSessionCookie, Value: token})
	assetRec := httptest.NewRecorder()
	h.ProxyHandler(assetRec, assetReq, "kan-1733")
	if assetRec.Code != http.StatusOK {
		t.Fatalf("expected asset status %d, got %d", http.StatusOK, assetRec.Code)
	}
	if backendRequestPath != "/themes/pmahomme/css/theme.css" {
		t.Fatalf("expected rewritten asset path, got %q", backendRequestPath)
	}

	csrfReq := httptest.NewRequest(http.MethodPost, "/api/admin/mysql/console/kan-1733/proxy/index.php?route=%2Fdatabase%2Fstructure&token=pma-csrf-token", nil)
	csrfRec := httptest.NewRecorder()
	h.ProxyHandler(csrfRec, csrfReq, "kan-1733")
	if csrfRec.Code != http.StatusOK {
		t.Fatalf("expected csrf request status %d, got %d", http.StatusOK, csrfRec.Code)
	}
	if backendRequestPath != "/index.php" {
		t.Fatalf("expected rewritten csrf path, got %q", backendRequestPath)
	}
	if backendQuery.Get("token") != "pma-csrf-token" {
		t.Fatalf("expected phpMyAdmin csrf token to be preserved, got query %#v", backendQuery)
	}
}

func TestProxyHandlerPreservesRouteOnTokenBootstrapRedirect(t *testing.T) {
	k8sClient := readyFakeClient()
	h, err := New(Config{
		ConsoleConfig: mysqlConfig(),
		ListServices:  mysqlServices,
		GetSecret:     func(string, string) (*v1.Secret, error) { return mysqlSecret("cms", "secret"), nil },
		Kubernetes:    k8sClient,
		Logger:        zap.NewNop(),
	})
	if err != nil {
		t.Fatal(err)
	}

	token := storeTestSession(t, h, "kan-1733")
	request := httptest.NewRequest(
		http.MethodGet,
		"/api/admin/mysql/console/kan-1733/proxy/index.php?route=%2Fsql&db=cms&table=gambling_limits_jobs&token="+url.QueryEscape(token),
		nil,
	)
	recorder := httptest.NewRecorder()

	h.ProxyHandler(recorder, request, "kan-1733")

	if recorder.Code != http.StatusTemporaryRedirect {
		t.Fatalf("expected redirect %d, got %d", http.StatusTemporaryRedirect, recorder.Code)
	}
	location := recorder.Header().Get("Location")
	if location == "" {
		t.Fatal("expected redirect location")
	}
	parsed, err := url.Parse(location)
	if err != nil {
		t.Fatalf("parse redirect location: %v", err)
	}
	parsedQuery := parsed.Query()
	if got := parsed.Path; got != "/api/admin/mysql/console/kan-1733/proxy/index.php" {
		t.Fatalf("expected redirect path %q, got %q", "/api/admin/mysql/console/kan-1733/proxy/index.php", got)
	}
	for key, want := range map[string]string{
		"route": "/sql",
		"db":    "cms",
		"table": "gambling_limits_jobs",
	} {
		if got := parsedQuery.Get(key); got != want {
			t.Fatalf("expected query %s=%q, got %q in %q", key, want, got, location)
		}
	}
	if got := parsedQuery.Get("token"); got != "" {
		t.Fatalf("expected token removed from redirect query, got %q", got)
	}
	var foundCookie bool
	for _, cookie := range recorder.Result().Cookies() {
		if cookie.Name != mysqlSessionCookie {
			continue
		}
		foundCookie = true
		if cookie.Path != "/api/admin/mysql/console/kan-1733/proxy/" {
			t.Fatalf("expected mysql session cookie path %q, got %q", "/api/admin/mysql/console/kan-1733/proxy/", cookie.Path)
		}
	}
	if !foundCookie {
		t.Fatalf("expected %s cookie in redirect response", mysqlSessionCookie)
	}
}

func TestProxyHandlerForwardsSQLPostBodyHeadersAndCookies(t *testing.T) {
	var backendMethod string
	var backendRequestPath string
	var backendQuery url.Values
	var backendBody string
	var backendContentType string
	var backendCookie string

	defaultTransport := http.DefaultTransport
	http.DefaultTransport = roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		backendMethod = req.Method
		backendRequestPath = req.URL.Path
		backendQuery = req.URL.Query()
		backendContentType = req.Header.Get("Content-Type")
		backendCookie = req.Header.Get("Cookie")
		body, err := io.ReadAll(req.Body)
		if err != nil {
			t.Fatalf("read backend request body: %v", err)
		}
		backendBody = string(body)
		return &http.Response{
			StatusCode:    http.StatusOK,
			Status:        "200 OK",
			Header:        http.Header{},
			Body:          io.NopCloser(strings.NewReader(`{"ok":true}`)),
			ContentLength: 11,
			Request:       req,
		}, nil
	})
	defer func() {
		http.DefaultTransport = defaultTransport
	}()

	k8sClient := readyFakeClient()
	h, err := New(Config{
		ConsoleConfig: mysqlConfig(),
		ListServices:  mysqlServices,
		GetSecret:     func(string, string) (*v1.Secret, error) { return mysqlSecret("cms", "secret"), nil },
		Kubernetes:    k8sClient,
		Logger:        zap.NewNop(),
	})
	if err != nil {
		t.Fatal(err)
	}

	token := storeTestSession(t, h, "kan-1733")
	form := url.Values{
		"token":     {"pma-csrf-token"},
		"server":    {"1"},
		"db":        {"cms"},
		"sql_query": {"SELECT 1 AS ok, NOW() AS now_time"},
	}
	request := httptest.NewRequest(http.MethodPost, "/api/admin/mysql/console/kan-1733/proxy/index.php?route=%2Fimport", strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.AddCookie(&http.Cookie{Name: mysqlSessionCookie, Value: token})
	request.AddCookie(&http.Cookie{Name: phpMyAdminCSRFCookie, Value: "fresh-pma-token"})
	request.AddCookie(&http.Cookie{Name: "phpMyAdmin", Value: "php-session"})
	recorder := httptest.NewRecorder()

	h.ProxyHandler(recorder, request, "kan-1733")

	if recorder.Code != http.StatusOK {
		t.Fatalf("expected SQL POST status %d, got %d", http.StatusOK, recorder.Code)
	}
	if backendMethod != http.MethodPost {
		t.Fatalf("expected backend method POST, got %q", backendMethod)
	}
	if backendRequestPath != "/index.php" {
		t.Fatalf("expected backend path /index.php, got %q", backendRequestPath)
	}
	if backendQuery.Get("route") != "/import" {
		t.Fatalf("expected import route query to be preserved, got %#v", backendQuery)
	}
	if backendQuery.Get("token") != "fresh-pma-token" {
		t.Fatalf("expected fresh phpMyAdmin token in backend query, got %#v", backendQuery)
	}
	if backendQuery.Get("server") != "1" {
		t.Fatalf("expected default server query param, got %#v", backendQuery)
	}
	if backendContentType != "application/x-www-form-urlencoded" {
		t.Fatalf("expected form content type, got %q", backendContentType)
	}
	if !strings.Contains(backendCookie, "phpMyAdmin=php-session") {
		t.Fatalf("expected phpMyAdmin cookie to be forwarded, got %q", backendCookie)
	}
	parsedBody, err := url.ParseQuery(backendBody)
	if err != nil {
		t.Fatalf("parse backend body: %v", err)
	}
	for key, want := range map[string]string{
		"token":     "pma-csrf-token",
		"server":    "1",
		"db":        "cms",
		"sql_query": "SELECT 1 AS ok, NOW() AS now_time",
	} {
		if got := parsedBody.Get(key); got != want {
			t.Fatalf("backend form %s = %q, want %q; raw body %q", key, got, want, backendBody)
		}
	}
}

func TestProxyHandlerNormalizesSQLPostWithoutServer(t *testing.T) {
	var backendQuery url.Values
	var backendBody string

	defaultTransport := http.DefaultTransport
	http.DefaultTransport = roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		backendQuery = req.URL.Query()
		body, err := io.ReadAll(req.Body)
		if err != nil {
			t.Fatalf("read backend request body: %v", err)
		}
		backendBody = string(body)
		return &http.Response{
			StatusCode:    http.StatusOK,
			Status:        "200 OK",
			Header:        http.Header{},
			Body:          io.NopCloser(strings.NewReader(`{"ok":true}`)),
			ContentLength: 11,
			Request:       req,
		}, nil
	})
	defer func() {
		http.DefaultTransport = defaultTransport
	}()

	k8sClient := readyFakeClient()
	h, err := New(Config{
		ConsoleConfig: mysqlConfig(),
		ListServices:  mysqlServices,
		GetSecret:     func(string, string) (*v1.Secret, error) { return mysqlSecret("cms", "secret"), nil },
		Kubernetes:    k8sClient,
		Logger:        zap.NewNop(),
	})
	if err != nil {
		t.Fatal(err)
	}

	token := storeTestSession(t, h, "kan-1733")
	form := url.Values{
		"token":     {"undefined"},
		"db":        {"cms"},
		"sql_query": {"SELECT 1 AS ok, NOW() AS now_time"},
	}
	request := httptest.NewRequest(http.MethodPost, "/api/admin/mysql/console/kan-1733/proxy/index.php?route=%2Fimport", strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.AddCookie(&http.Cookie{Name: mysqlSessionCookie, Value: token})
	request.AddCookie(&http.Cookie{Name: phpMyAdminCSRFCookie, Value: "fresh-pma-token"})
	request.AddCookie(&http.Cookie{Name: "phpMyAdmin", Value: "php-session"})
	recorder := httptest.NewRecorder()

	h.ProxyHandler(recorder, request, "kan-1733")

	if recorder.Code != http.StatusOK {
		t.Fatalf("expected SQL POST status %d, got %d", http.StatusOK, recorder.Code)
	}
	if backendQuery.Get("server") != "1" {
		t.Fatalf("expected default server query param, got %#v", backendQuery)
	}
	parsedBody, err := url.ParseQuery(backendBody)
	if err != nil {
		t.Fatalf("parse backend body: %v", err)
	}
	if got := parsedBody.Get("server"); got != "1" {
		t.Fatalf("backend form server = %q, want 1; raw body %q", got, backendBody)
	}
	if got := parsedBody.Get("token"); got != "fresh-pma-token" {
		t.Fatalf("backend form token = %q, want fresh-pma-token; raw body %q", got, backendBody)
	}
	if got := parsedBody.Get("sql_query"); got != "SELECT 1 AS ok, NOW() AS now_time" {
		t.Fatalf("backend form sql_query = %q; raw body %q", got, backendBody)
	}
}

func TestProxyHandlerPreservesInlineEditPostFields(t *testing.T) {
	var backendQuery url.Values
	var backendBody string

	defaultTransport := http.DefaultTransport
	http.DefaultTransport = roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		backendQuery = req.URL.Query()
		body, err := io.ReadAll(req.Body)
		if err != nil {
			t.Fatalf("read backend request body: %v", err)
		}
		backendBody = string(body)
		return &http.Response{
			StatusCode: http.StatusOK,
			Status:     "200 OK",
			Header: http.Header{
				"Content-Type": []string{"application/json; charset=utf-8"},
			},
			Body:          io.NopCloser(strings.NewReader(`{"success":true}`)),
			ContentLength: 16,
			Request:       req,
		}, nil
	})
	defer func() {
		http.DefaultTransport = defaultTransport
	}()

	k8sClient := readyFakeClient()
	h, err := New(Config{
		ConsoleConfig: mysqlConfig(),
		ListServices:  mysqlServices,
		GetSecret:     func(string, string) (*v1.Secret, error) { return mysqlSecret("cms", "secret"), nil },
		Kubernetes:    k8sClient,
		Logger:        zap.NewNop(),
	})
	if err != nil {
		t.Fatal(err)
	}

	token := storeTestSession(t, h, "kan-1733")
	form := url.Values{
		"ajax_request":            {"true"},
		"ajax_page_request":       {"true"},
		"token":                   {"undefined"},
		"db":                      {"cms"},
		"table":                   {"gambling_limits_jobs"},
		"where_clause":            {"`gambling_limits_jobs`.`id` = 1"},
		"where_clause_signature":  {"signed-row-clause"},
		"clause_is_unique":        {"1"},
		"fields[status]":          {"2"},
		"fields_name[multi_edit]": {"status"},
		"rel_fields_list":         {"status"},
	}
	request := httptest.NewRequest(http.MethodPost, "/api/admin/mysql/console/kan-1733/proxy/index.php?route=%2Ftable%2Freplace&ajax_request=true&ajax_page_request=true&token=undefined", strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded; charset=UTF-8")
	request.AddCookie(&http.Cookie{Name: mysqlSessionCookie, Value: token})
	request.AddCookie(&http.Cookie{Name: phpMyAdminCSRFCookie, Value: "fresh-pma-token"})
	request.AddCookie(&http.Cookie{Name: "phpMyAdmin", Value: "php-session"})
	recorder := httptest.NewRecorder()

	h.ProxyHandler(recorder, request, "kan-1733")

	if recorder.Code != http.StatusOK {
		t.Fatalf("expected inline edit POST status %d, got %d", http.StatusOK, recorder.Code)
	}
	for key, want := range map[string]string{
		"route":             "/table/replace",
		"ajax_request":      "true",
		"ajax_page_request": "true",
		"token":             "fresh-pma-token",
		"server":            "1",
	} {
		if got := backendQuery.Get(key); got != want {
			t.Fatalf("backend query %s = %q, want %q; query %#v", key, got, want, backendQuery)
		}
	}
	parsedBody, err := url.ParseQuery(backendBody)
	if err != nil {
		t.Fatalf("parse backend body: %v", err)
	}
	for key, want := range map[string]string{
		"token":                   "fresh-pma-token",
		"server":                  "1",
		"db":                      "cms",
		"table":                   "gambling_limits_jobs",
		"where_clause":            "`gambling_limits_jobs`.`id` = 1",
		"where_clause_signature":  "signed-row-clause",
		"clause_is_unique":        "1",
		"fields[status]":          "2",
		"fields_name[multi_edit]": "status",
		"rel_fields_list":         "status",
	} {
		if got := parsedBody.Get(key); got != want {
			t.Fatalf("backend form %s = %q, want %q; raw body %q", key, got, want, backendBody)
		}
	}
}

func TestProxyHandlerSkipsHtmlRewriteForPostRedirect(t *testing.T) {
	var backendQuery url.Values
	upstreamBody := `<html><head><title>phpMyAdmin</title></head><body>redirecting</body></html>`

	defaultTransport := http.DefaultTransport
	http.DefaultTransport = roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		backendQuery = req.URL.Query()
		return &http.Response{
			StatusCode: http.StatusFound,
			Status:     "302 Found",
			Header: http.Header{
				"Content-Type": []string{"text/html; charset=utf-8"},
				"Location":     []string{"/index.php?route=/sql&db=cms&table=gambling_limits_jobs"},
			},
			Body:          io.NopCloser(strings.NewReader(upstreamBody)),
			ContentLength: int64(len(upstreamBody)),
			Request:       req,
		}, nil
	})
	defer func() {
		http.DefaultTransport = defaultTransport
	}()

	k8sClient := readyFakeClient()
	h, err := New(Config{
		ConsoleConfig: mysqlConfig(),
		ListServices:  mysqlServices,
		GetSecret:     func(string, string) (*v1.Secret, error) { return mysqlSecret("cms", "secret"), nil },
		Kubernetes:    k8sClient,
		Logger:        zap.NewNop(),
	})
	if err != nil {
		t.Fatal(err)
	}

	token := storeTestSession(t, h, "kan-1733")
	request := httptest.NewRequest(
		http.MethodPost,
		"/api/admin/mysql/console/kan-1733/proxy/index.php?route=%2Fimport",
		nil,
	)
	request.AddCookie(&http.Cookie{Name: mysqlSessionCookie, Value: token})
	recorder := httptest.NewRecorder()

	h.ProxyHandler(recorder, request, "kan-1733")

	if recorder.Code != http.StatusFound {
		t.Fatalf("expected redirect status %d, got %d", http.StatusFound, recorder.Code)
	}
	if backendQuery.Get("route") != "/import" {
		t.Fatalf("backend route = %q, want /import", backendQuery.Get("route"))
	}
	if got := recorder.Header().Get("Location"); got != "/api/admin/mysql/console/kan-1733/proxy/index.php?route=/sql&db=cms&table=gambling_limits_jobs" {
		t.Fatalf("rewritten redirect = %q", got)
	}
	body := recorder.Body.String()
	if strings.Contains(body, `data-admin-gateway-pma-bootstrap="true"`) {
		t.Fatalf("expected redirect response body to stay untouched, got %s", body)
	}
	if body != upstreamBody {
		t.Fatalf("expected upstream body to be preserved, got %q", body)
	}
}

func TestProxyHandlerPreservesEditRowSignedQuery(t *testing.T) {
	var backendQuery url.Values

	defaultTransport := http.DefaultTransport
	http.DefaultTransport = roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		backendQuery = req.URL.Query()
		return &http.Response{
			StatusCode:    http.StatusOK,
			Status:        "200 OK",
			Header:        http.Header{"Content-Type": []string{"text/html; charset=utf-8"}},
			Body:          io.NopCloser(strings.NewReader(`<html><head><title>phpMyAdmin</title></head><body>Edit row</body></html>`)),
			ContentLength: 70,
			Request:       req,
		}, nil
	})
	defer func() {
		http.DefaultTransport = defaultTransport
	}()

	k8sClient := readyFakeClient()
	h, err := New(Config{
		ConsoleConfig: mysqlConfig(),
		ListServices:  mysqlServices,
		GetSecret:     func(string, string) (*v1.Secret, error) { return mysqlSecret("cms", "secret"), nil },
		Kubernetes:    k8sClient,
		Logger:        zap.NewNop(),
	})
	if err != nil {
		t.Fatal(err)
	}

	token := storeTestSession(t, h, "kan-1733")
	request := httptest.NewRequest(
		http.MethodGet,
		"/api/admin/mysql/console/kan-1733/proxy/index.php?route=%2Ftable%2Fchange&db=cms&table=gambling_limits_jobs&where_clause=%60gambling_limits_jobs%60.%60id%60+%3D+1&where_clause_signature=signed-row-clause&clause_is_unique=1&token=undefined",
		nil,
	)
	request.AddCookie(&http.Cookie{Name: mysqlSessionCookie, Value: token})
	request.AddCookie(&http.Cookie{Name: phpMyAdminCSRFCookie, Value: "fresh-pma-token"})
	recorder := httptest.NewRecorder()

	h.ProxyHandler(recorder, request, "kan-1733")

	if recorder.Code != http.StatusOK {
		t.Fatalf("expected edit row GET status %d, got %d", http.StatusOK, recorder.Code)
	}
	for key, want := range map[string]string{
		"route":                  "/table/change",
		"db":                     "cms",
		"table":                  "gambling_limits_jobs",
		"where_clause":           "`gambling_limits_jobs`.`id` = 1",
		"where_clause_signature": "signed-row-clause",
		"clause_is_unique":       "1",
		"token":                  "fresh-pma-token",
	} {
		if got := backendQuery.Get(key); got != want {
			t.Fatalf("backend query %s = %q, want %q; query %#v", key, got, want, backendQuery)
		}
	}
}

func TestProxyHandlerSanitizesBrokenPhpMyAdminAjaxQuery(t *testing.T) {
	var backendQuery url.Values

	defaultTransport := http.DefaultTransport
	http.DefaultTransport = roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		backendQuery = req.URL.Query()
		return &http.Response{
			StatusCode:    http.StatusOK,
			Status:        "200 OK",
			Header:        http.Header{},
			Body:          io.NopCloser(strings.NewReader(`{"ok":true}`)),
			ContentLength: 11,
			Request:       req,
		}, nil
	})
	defer func() {
		http.DefaultTransport = defaultTransport
	}()

	k8sClient := readyFakeClient()
	h, err := New(Config{
		ConsoleConfig: mysqlConfig(),
		ListServices:  mysqlServices,
		GetSecret:     func(string, string) (*v1.Secret, error) { return mysqlSecret("cms", "secret"), nil },
		Kubernetes:    k8sClient,
		Logger:        zap.NewNop(),
	})
	if err != nil {
		t.Fatal(err)
	}

	token := storeTestSession(t, h, "kan-1733")
	request := httptest.NewRequest(
		http.MethodGet,
		"/api/admin/mysql/console/kan-1733/proxy/index.php?route=%2Ftable%2Fchange&ajax_request=trueundefinedajax_page_request%3Dtrue&token=undefined&where_clause=%60articles%60.%60id%60+%3D+1",
		nil,
	)
	request.AddCookie(&http.Cookie{Name: mysqlSessionCookie, Value: token})
	request.AddCookie(&http.Cookie{Name: phpMyAdminCSRFCookie, Value: "fresh-pma-token"})
	recorder := httptest.NewRecorder()

	h.ProxyHandler(recorder, request, "kan-1733")

	if recorder.Code != http.StatusOK {
		t.Fatalf("expected sanitized AJAX status %d, got %d", http.StatusOK, recorder.Code)
	}
	if got := backendQuery.Get("token"); got != "fresh-pma-token" {
		t.Fatalf("expected fresh phpMyAdmin token to be attached, got query %#v", backendQuery)
	}
	if got := backendQuery.Get("ajax_request"); got != "true" {
		t.Fatalf("ajax_request = %q, want true; query %#v", got, backendQuery)
	}
	if got := backendQuery.Get("ajax_page_request"); got != "true" {
		t.Fatalf("ajax_page_request = %q, want true; query %#v", got, backendQuery)
	}
	if got := backendQuery.Get("where_clause"); got != "`articles`.`id` = 1" {
		t.Fatalf("where_clause = %q, want row clause; query %#v", got, backendQuery)
	}
}

func TestProxyHandlerStripsFunctionsScriptFromAjaxJSON(t *testing.T) {
	defaultTransport := http.DefaultTransport
	http.DefaultTransport = roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		body := `{"scripts":[{"name":"functions.js","fire":1},{"name":"table/change.js","fire":1},{"name":"js/dist/functions.js?v=5.2.3"},{"name":"js/dist/table/change.js?v=5.2.3"}],"message":"<script src=\"/js/dist/functions.js?v=5.2.3\"></script><div>ok</div>"}`
		return &http.Response{
			StatusCode: http.StatusOK,
			Status:     "200 OK",
			Header: http.Header{
				"Content-Type": []string{"application/json; charset=utf-8"},
			},
			Body:          io.NopCloser(strings.NewReader(body)),
			ContentLength: int64(len(body)),
			Request:       req,
		}, nil
	})
	defer func() {
		http.DefaultTransport = defaultTransport
	}()

	k8sClient := readyFakeClient()
	h, err := New(Config{
		ConsoleConfig: mysqlConfig(),
		ListServices:  mysqlServices,
		GetSecret:     func(string, string) (*v1.Secret, error) { return mysqlSecret("cms", "secret"), nil },
		Kubernetes:    k8sClient,
		Logger:        zap.NewNop(),
	})
	if err != nil {
		t.Fatal(err)
	}

	token := storeTestSession(t, h, "kan-1733")
	request := httptest.NewRequest(
		http.MethodGet,
		"/api/admin/mysql/console/kan-1733/proxy/index.php?route=%2Ftable%2Fchange&ajax_request=true&ajax_page_request=true&token=pma-csrf-token",
		nil,
	)
	request.AddCookie(&http.Cookie{Name: mysqlSessionCookie, Value: token})
	recorder := httptest.NewRecorder()

	h.ProxyHandler(recorder, request, "kan-1733")

	if recorder.Code != http.StatusOK {
		t.Fatalf("expected AJAX JSON status %d, got %d", http.StatusOK, recorder.Code)
	}
	body := recorder.Body.String()
	if strings.Contains(body, `js/dist/functions.js`) {
		t.Fatalf("expected AJAX JSON to strip functions.js, got %s", body)
	}
	if strings.Contains(body, `"name":"functions.js"`) {
		t.Fatalf("expected AJAX JSON to strip basename functions.js entry, got %s", body)
	}
	if !strings.Contains(body, `"name":"admin-gateway-validator-shim.js"`) {
		t.Fatalf("expected AJAX JSON to replace functions.js with validator shim, got %s", body)
	}
	if !strings.Contains(body, `"name":"table/change.js"`) {
		t.Fatalf("expected AJAX JSON to keep basename table/change.js, got %s", body)
	}
	if !strings.Contains(body, `js/dist/table/change.js?v=5.2.3`) {
		t.Fatalf("expected AJAX JSON to keep table/change.js, got %s", body)
	}
	if !strings.Contains(body, `ok`) {
		t.Fatalf("expected AJAX JSON message to keep content, got %s", body)
	}
}

func TestProxyHandlerServesValidatorShim(t *testing.T) {
	defaultTransport := http.DefaultTransport
	http.DefaultTransport = roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		t.Fatalf("validator shim request should not be proxied upstream")
		return nil, nil
	})
	defer func() {
		http.DefaultTransport = defaultTransport
	}()

	k8sClient := readyFakeClient()
	h, err := New(Config{
		ConsoleConfig: mysqlConfig(),
		ListServices:  mysqlServices,
		GetSecret:     func(string, string) (*v1.Secret, error) { return mysqlSecret("cms", "secret"), nil },
		Kubernetes:    k8sClient,
		Logger:        zap.NewNop(),
	})
	if err != nil {
		t.Fatal(err)
	}

	token := storeTestSession(t, h, "kan-1733")
	request := httptest.NewRequest(http.MethodGet, "/api/admin/mysql/console/kan-1733/proxy/js/dist/admin-gateway-validator-shim.js?v=5.2.3", nil)
	request.AddCookie(&http.Cookie{Name: mysqlSessionCookie, Value: token})
	recorder := httptest.NewRecorder()

	h.ProxyHandler(recorder, request, "kan-1733")

	if recorder.Code != http.StatusOK {
		t.Fatalf("expected validator shim status %d, got %d", http.StatusOK, recorder.Code)
	}
	if got := recorder.Header().Get("Content-Type"); !strings.Contains(got, "application/javascript") {
		t.Fatalf("expected javascript content type, got %q", got)
	}
	if body := recorder.Body.String(); !strings.Contains(body, "window.extendingValidatorMessages") {
		t.Fatalf("expected validator shim body, got %s", body)
	}
}

func TestNormalizePhpMyAdminUpstreamPathMapsDynamicMessagesEndpoint(t *testing.T) {
	routePrefix := "/api/admin/mysql/console/kan-1733/proxy"

	got := normalizePhpMyAdminUpstreamPath(routePrefix+"/js/dist/messages.php", routePrefix)

	if got != "/js/messages.php" {
		t.Fatalf("expected phpMyAdmin messages endpoint rewrite, got %q", got)
	}
}

func TestRewritePhpMyAdminHTMLPrefixesAssetsAndInjectsBootstrap(t *testing.T) {
	routePrefix := "/api/admin/mysql/console/kan-1733/proxy"
	html := `<html><head><title>phpMyAdmin</title></head><body>` +
		`<script src="/js/messages.php?v=5.2.3"></script>` +
		`<img src="/themes/pmahomme/img/logo_right.png">` +
		`<a href="/index.php?route=/database/structure&db=cms">cms</a>` +
		`<form action="/index.php?route=/import"></form>` +
		`</body></html>`

	rewritten := rewritePhpMyAdminHTML(html, routePrefix, false)

	for _, want := range []string{
		`data-admin-gateway-pma-bootstrap="true"`,
		`src="/api/admin/mysql/console/kan-1733/proxy/js/messages.php?v=5.2.3"`,
		`src="/api/admin/mysql/console/kan-1733/proxy/themes/pmahomme/img/logo_right.png"`,
		`href="/api/admin/mysql/console/kan-1733/proxy/index.php?route=/database/structure&db=cms"`,
		`action="/api/admin/mysql/console/kan-1733/proxy/index.php?route=/import"`,
		`setParam(c,"arg_separator","&")`,
		`setParam(c,"rootPath",prefix)`,
		`history[name]=function(state,title,url)`,
		`XMLHttpRequest.prototype.open=function(method,url)`,
		`jq.ajaxPrefilter(function(options)`,
		`setParam(c,"common_query",mergeQuery`,
		`setParam(c,"server","1")`,
		`ensureValidatorMessages`,
		`window.extendingValidatorMessages=function()`,
		`document.addEventListener("submit",ensurePostForms,true)`,
	} {
		if !strings.Contains(rewritten, want) {
			t.Fatalf("expected rewritten HTML to contain %q, got %s", want, rewritten)
		}
	}
}

func TestPhpMyAdminRuntimeBootstrapNormalizesDynamicWritePaths(t *testing.T) {
	routePrefix := "/api/admin/mysql/console/kan-1733/proxy"

	script := phpMyAdminRuntimeBootstrapScript(routePrefix)

	for _, want := range []string{
		`function normalizeUrl(u)`,
		`XMLHttpRequest.prototype.open=function(method,url)`,
		`window.fetch=function(input,init)`,
		`jq.ajaxPrefilter(function(options)`,
		`f.setAttribute('action',normalizeUrl(action))`,
		`setParam(c,"common_query",mergeQuery`,
		`params.set("token",token)`,
	} {
		if !strings.Contains(script, want) {
			t.Fatalf("expected bootstrap to contain %q, got %s", want, script)
		}
	}
}

func TestRewritePhpMyAdminHTMLForcesCommonParamsRootPath(t *testing.T) {
	routePrefix := "/api/admin/mysql/console/kan-1733/proxy"
	html := `<html><head><script>window.CommonParams={get:function(k){return k==="rootPath"?"/index.php":"";},set:function(){}};</script></head><body></body></html>`

	rewritten := rewritePhpMyAdminHTML(html, routePrefix, false)

	if !strings.Contains(rewritten, `setParam(c,"rootPath",prefix)`) {
		t.Fatalf("expected bootstrap to force rootPath to proxy prefix, got %s", rewritten)
	}
	if strings.Contains(rewritten, `if(!root||root==="/")setParam(c,"rootPath",prefix)`) {
		t.Fatalf("expected rootPath assignment not to depend on existing value, got %s", rewritten)
	}
}

func TestRewritePhpMyAdminHTMLDedupeDistScripts(t *testing.T) {
	routePrefix := "/api/admin/mysql/console/kan-1733/proxy"
	html := `<html><head><title>phpMyAdmin</title>` +
		`<script src="/js/dist/functions.js?v=5.2.3"></script>` +
		`<script src="/js/dist/functions.js?v=5.2.3"></script>` +
		`<script defer src="/api/admin/mysql/console/kan-1733/proxy/js/dist/table/change.js?v=5.2.3"></script>` +
		`<script defer src="/js/dist/table/change.js?v=5.2.3"></script>` +
		`<script src="/js/messages.php?v=5.2.3"></script>` +
		`<script src="/js/messages.php?v=5.2.3"></script>` +
		`</head><body></body></html>`

	rewritten := rewritePhpMyAdminHTML(html, routePrefix, false)

	if got := strings.Count(rewritten, `js/dist/functions.js?v=5.2.3`); got != 1 {
		t.Fatalf("expected one functions.js include, got %d in %s", got, rewritten)
	}
	if got := strings.Count(rewritten, `js/dist/table/change.js?v=5.2.3`); got != 1 {
		t.Fatalf("expected one table/change.js include, got %d in %s", got, rewritten)
	}
	if got := strings.Count(rewritten, `js/messages.php?v=5.2.3`); got != 2 {
		t.Fatalf("expected non-dist dynamic scripts to be left untouched, got %d in %s", got, rewritten)
	}
	if got := strings.Count(rewritten, `data-admin-gateway-pma-bootstrap="true"`); got != 1 {
		t.Fatalf("expected one bootstrap script, got %d in %s", got, rewritten)
	}
}

func TestRewritePhpMyAdminAjaxJSONPrefixesNavigationURLs(t *testing.T) {
	routePrefix := "/api/admin/mysql/console/kan-1733/proxy"
	body := []byte(`{
		"redirect_url": "/index.php?route=/sql&db=cms&table=gambling_limits",
		"reload_url": "https://admin-gateway.dev.example.com/index.php?route=/database/structure&db=cms",
		"menuHash": "<a href=\"/index.php?route=/sql&db=cms&table=gambling_limits_jobs\">jobs</a>",
		"scripts": ["js/dist/table/change.js", "/js/dist/functions.js?v=5.2.3"]
	}`)

	rewritten, changed := rewritePhpMyAdminAjaxJSON(body, routePrefix)
	if !changed {
		t.Fatalf("expected AJAX JSON to be rewritten")
	}

	var payload map[string]any
	if err := json.Unmarshal(rewritten, &payload); err != nil {
		t.Fatalf("decode rewritten JSON: %v", err)
	}
	for key, want := range map[string]string{
		"redirect_url": routePrefix + "/index.php?route=/sql&db=cms&table=gambling_limits",
		"reload_url":   routePrefix + "/index.php?route=/database/structure&db=cms",
	} {
		if got := payload[key]; got != want {
			t.Fatalf("expected %s %q, got %#v in %s", key, want, got, rewritten)
		}
	}
	if got, _ := payload["menuHash"].(string); !strings.Contains(got, `href="`+routePrefix+`/index.php?route=/sql&db=cms&table=gambling_limits_jobs"`) {
		t.Fatalf("expected menuHash link to be prefixed, got %#v", payload["menuHash"])
	}
	scripts, ok := payload["scripts"].([]any)
	if !ok || len(scripts) != 2 || scripts[1] != phpMyAdminValidatorShim {
		t.Fatalf("expected functions.js to be replaced by validator shim, got %#v", payload["scripts"])
	}
}

func TestRewritePhpMyAdminHTMLStripsFunctionsScriptFromAjaxFragments(t *testing.T) {
	routePrefix := "/api/admin/mysql/console/kan-1733/proxy"
	html := `<div id="page_content">` +
		`<script src="/js/dist/functions.js?v=5.2.3"></script>` +
		`<script defer src="/js/dist/table/change.js?v=5.2.3"></script>` +
		`<script src="/js/messages.php?v=5.2.3"></script>` +
		`</div>`

	rewritten := rewritePhpMyAdminHTML(html, routePrefix, true)

	if strings.Contains(rewritten, `js/dist/functions.js`) {
		t.Fatalf("expected AJAX fragment to strip functions.js, got %s", rewritten)
	}
	if !strings.Contains(rewritten, `src="/api/admin/mysql/console/kan-1733/proxy/js/dist/table/change.js?v=5.2.3"`) {
		t.Fatalf("expected AJAX fragment to keep table/change.js, got %s", rewritten)
	}
	if !strings.Contains(rewritten, `src="/api/admin/mysql/console/kan-1733/proxy/js/messages.php?v=5.2.3"`) {
		t.Fatalf("expected AJAX fragment to keep dynamic messages script, got %s", rewritten)
	}
}

func TestRewritePhpMyAdminLocationKeepsRedirectsUnderProxyPrefix(t *testing.T) {
	routePrefix := "/api/admin/mysql/console/kan-1733/proxy"

	got := rewritePhpMyAdminLocation("/index.php?route=/database/structure&db=cms", routePrefix)

	want := "/api/admin/mysql/console/kan-1733/proxy/index.php?route=/database/structure&db=cms"
	if got != want {
		t.Fatalf("expected rewritten redirect %q, got %q", want, got)
	}
}

func TestProxyHandlerDecodesCompressedHTMLBeforeRewrite(t *testing.T) {
	var acceptEncoding string

	defaultTransport := http.DefaultTransport
	http.DefaultTransport = roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		acceptEncoding = req.Header.Get("Accept-Encoding")
		html := `<html><head><title>phpMyAdmin</title></head><body><input type="hidden" name="token" value="fresh-pma-token"><script src="/js/messages.php?v=5.2.3"></script></body></html>`
		var compressed bytes.Buffer
		writer := gzip.NewWriter(&compressed)
		if _, err := writer.Write([]byte(html)); err != nil {
			t.Fatalf("write gzip body: %v", err)
		}
		if err := writer.Close(); err != nil {
			t.Fatalf("close gzip body: %v", err)
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Status:     "200 OK",
			Header: http.Header{
				"Content-Type":     []string{"text/html; charset=utf-8"},
				"Content-Encoding": []string{"gzip"},
			},
			Body:          io.NopCloser(bytes.NewReader(compressed.Bytes())),
			ContentLength: int64(compressed.Len()),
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
		Deployment:  "admin-gateway-phpmyadmin-kan-1733",
		Service:     "admin-gateway-phpmyadmin-kan-1733",
		Host:        "admin-gateway-phpmyadmin-kan-1733." + namespace + ".svc.cluster.local",
		Port:        phpMyAdminServicePort,
		LastAccess:  time.Now().UTC(),
	}
	k8sClient := kubefake.NewSimpleClientset(&appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: instance.Deployment, Namespace: namespace},
		Status:     appsv1.DeploymentStatus{ReadyReplicas: 1},
	})
	h, err := New(Config{
		ConsoleConfig: mysqlConfig(),
		Kubernetes:    k8sClient,
		Logger:        zap.NewNop(),
	})
	if err != nil {
		t.Fatal(err)
	}
	h.SetInstance("kan-1733", instance)
	token := storeTestSession(t, h, "kan-1733")

	request := httptest.NewRequest(http.MethodGet, "/api/admin/mysql/console/kan-1733/proxy/", nil)
	request.AddCookie(&http.Cookie{Name: mysqlSessionCookie, Value: token})
	recorder := httptest.NewRecorder()
	h.ProxyHandler(recorder, request, "kan-1733")

	if recorder.Code != http.StatusOK {
		t.Fatalf("expected %d, got %d: %s", http.StatusOK, recorder.Code, recorder.Body.String())
	}
	if acceptEncoding != "" {
		t.Fatalf("expected upstream Accept-Encoding to be stripped, got %q", acceptEncoding)
	}
	if recorder.Header().Get("Content-Encoding") != "" {
		t.Fatalf("expected rewritten response to be uncompressed, got Content-Encoding %q", recorder.Header().Get("Content-Encoding"))
	}
	body := recorder.Body.String()
	if !strings.Contains(body, `<title>phpMyAdmin</title>`) || !strings.Contains(body, `data-admin-gateway-pma-bootstrap`) {
		t.Fatalf("expected decoded rewritten HTML, got %q", body)
	}
	var foundTokenCookie bool
	for _, cookie := range recorder.Result().Cookies() {
		if cookie.Name == phpMyAdminCSRFCookie {
			foundTokenCookie = true
			if cookie.Value != "fresh-pma-token" {
				t.Fatalf("expected extracted phpMyAdmin token cookie, got %s=%q", cookie.Name, cookie.Value)
			}
			if cookie.Path != "/api/admin/mysql/console/kan-1733/proxy/" {
				t.Fatalf("expected phpMyAdmin token cookie path under proxy, got %q", cookie.Path)
			}
		}
	}
	if !foundTokenCookie {
		t.Fatalf("expected %s cookie in response, got %#v", phpMyAdminCSRFCookie, recorder.Result().Cookies())
	}
}

func TestSessionsUseSharedStoreAcrossHandlers(t *testing.T) {
	sharedStore := sessionstore.NewMemoryStore()
	h1, err := New(Config{
		ConsoleConfig: mysqlConfig(),
		SessionStore:  sharedStore,
		Kubernetes:    kubefake.NewSimpleClientset(),
		Logger:        zap.NewNop(),
	})
	if err != nil {
		t.Fatal(err)
	}
	h2, err := New(Config{
		ConsoleConfig: mysqlConfig(),
		SessionStore:  sharedStore,
		Kubernetes:    kubefake.NewSimpleClientset(),
		Logger:        zap.NewNop(),
	})
	if err != nil {
		t.Fatal(err)
	}

	if err := h1.storeSession(
		httptest.NewRequest(http.MethodGet, "/", nil).Context(),
		"shared-token",
		session{
			Environment: "kan-1733",
			MySQLHost:   "admin-gateway-phpmyadmin-kan-1733.admin-gateway.svc.cluster.local",
			ExpiresAt:   time.Now().Add(time.Minute),
		},
	); err != nil {
		t.Fatal(err)
	}

	stored, ok := h2.getSession("shared-token")
	if !ok {
		t.Fatal("expected second handler to read shared session")
	}
	if stored.Environment != "kan-1733" || stored.MySQLHost == "" {
		t.Fatalf("unexpected shared session: %#v", stored)
	}
}

func mysqlConfig(opts ...func(*config.MySQLConsoleConfig)) config.MySQLConsoleConfig {
	cfg := config.MySQLConsoleConfig{
		Enabled:           true,
		Image:             "phpmyadmin:5.2.3.1",
		ImagePullPolicy:   "IfNotPresent",
		PodNamespace:      "admin-gateway",
		MySQLPort:         3306,
		SecretName:        "mysql",
		SecretUserKey:     "username",
		SecretPasswordKey: "password",
		SessionTTL:        "10m",
		IdleTimeout:       "15m",
		CleanupInterval:   "30s",
		ReadinessTimeout:  "2s",
	}
	for _, opt := range opts {
		opt(&cfg)
	}
	return cfg
}

func mysqlServices(string) []environment.Service {
	return []environment.Service{
		{
			Name:        "mysql",
			Kind:        environment.ServiceKindMySQL,
			Environment: "kan-1733",
			Namespace:   "kan-1733-cms",
		},
	}
}

func mysqlSecret(username, password string) *v1.Secret {
	return &v1.Secret{
		Data: map[string][]byte{
			"username":           []byte(username),
			"password":           []byte(password),
			mysqlRootPasswordKey: []byte("root-secret"),
		},
	}
}

func readyFakeClient() *kubefake.Clientset {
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

func envMap(deployment *appsv1.Deployment) map[string]string {
	values := map[string]string{}
	for _, env := range deployment.Spec.Template.Spec.Containers[0].Env {
		values[env.Name] = env.Value
	}
	return values
}

func envVarsToMap(envVars []v1.EnvVar) map[string]string {
	values := map[string]string{}
	for _, env := range envVars {
		values[env.Name] = env.Value
	}
	return values
}

func assertEnv(t *testing.T, env map[string]string, key, want string) {
	t.Helper()
	if got := env[key]; got != want {
		t.Fatalf("%s = %q, want %q", key, got, want)
	}
}

func hasVolumeMount(mounts []v1.VolumeMount, name, mountPath string) bool {
	for _, mount := range mounts {
		if mount.Name == name && mount.MountPath == mountPath && mount.ReadOnly {
			return true
		}
	}
	return false
}

func hasConfigMapVolume(volumes []v1.Volume, name, configMapName string) bool {
	for _, volume := range volumes {
		if volume.Name == name && volume.ConfigMap != nil && volume.ConfigMap.Name == configMapName {
			return true
		}
	}
	return false
}

func storeTestSession(t *testing.T, h *Handler, environmentName string) string {
	t.Helper()
	token := "test-token"
	if err := h.storeSession(context.Background(), token, session{
		Environment: environmentName,
		MySQLHost:   "admin-gateway-phpmyadmin-kan-1733.admin-gateway.svc.cluster.local",
		ExpiresAt:   time.Now().Add(time.Minute),
	}); err != nil {
		t.Fatal(err)
	}
	return token
}
