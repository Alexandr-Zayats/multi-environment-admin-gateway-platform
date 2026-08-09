package logviewer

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

	"github.com/coder/websocket"
	"go.uber.org/zap"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

func TestSummarizePodIncludesContainers(t *testing.T) {
	pod := corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "api-123",
			Namespace: "dev-cms",
			Labels:    map[string]string{"app": "api"},
		},
		Spec: corev1.PodSpec{
			Containers: []corev1.Container{{Name: "api"}, {Name: "sidecar"}},
		},
		Status: corev1.PodStatus{
			Phase: corev1.PodRunning,
			ContainerStatuses: []corev1.ContainerStatus{
				{Name: "api", Ready: true, RestartCount: 2},
			},
		},
	}

	summary := summarizePod(pod)
	if summary.Name != "api-123" || summary.Namespace != "dev-cms" || summary.Phase != "Running" {
		t.Fatalf("unexpected pod summary: %#v", summary)
	}
	if len(summary.Containers) != 2 {
		t.Fatalf("expected 2 containers, got %d", len(summary.Containers))
	}
	if !summary.Containers[0].Ready || summary.Containers[0].Restarts != 2 {
		t.Fatalf("unexpected first container summary: %#v", summary.Containers[0])
	}
}

func TestParseTailLinesBounds(t *testing.T) {
	if got := parseTailLines(""); got != 200 {
		t.Fatalf("expected default tail 200, got %d", got)
	}
	if got := parseTailLines("10"); got != 10 {
		t.Fatalf("expected tail 10, got %d", got)
	}
	if got := parseTailLines("999999"); got != 5000 {
		t.Fatalf("expected capped tail 5000, got %d", got)
	}
}

func TestProbeAcceptsValidPodAndContainer(t *testing.T) {
	client := fake.NewSimpleClientset(&corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "api-123", Namespace: "dev-cms"},
		Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "php"}}},
		Status:     corev1.PodStatus{Phase: corev1.PodRunning},
	})
	handler, err := New(Config{Kubernetes: client})
	if err != nil {
		t.Fatalf("create handler: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/environments/dev-cms/logs/stream?probe=true&pod=api-123&container=php&tail=25", nil)
	rec := httptest.NewRecorder()

	handler.Probe(rec, req, "dev-cms")

	if rec.Code != http.StatusNoContent {
		t.Fatalf("expected probe status %d, got %d: %s", http.StatusNoContent, rec.Code, rec.Body.String())
	}
}

func TestProbeSurfacesMissingPod(t *testing.T) {
	client := fake.NewSimpleClientset()
	handler, err := New(Config{Kubernetes: client})
	if err != nil {
		t.Fatalf("create handler: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/environments/dev-cms/logs/stream?probe=true&pod=missing&container=php", nil)
	rec := httptest.NewRecorder()

	handler.Probe(rec, req, "dev-cms")

	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected probe status %d, got %d: %s", http.StatusNotFound, rec.Code, rec.Body.String())
	}
}

func TestSelectedContainersPrefersLabeledContainer(t *testing.T) {
	pod := corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Labels: map[string]string{"app.kubernetes.io/name": "worker"},
		},
		Spec: corev1.PodSpec{
			Containers: []corev1.Container{{Name: "api"}, {Name: "worker"}, {Name: "sidecar"}},
		},
	}

	containers := selectedContainers(pod, "")
	if len(containers) != 1 || containers[0] != "worker" {
		t.Fatalf("expected labeled container 'worker', got %#v", containers)
	}
}

func TestStreamSendsReadyLineAndCompleteEventsInOrder(t *testing.T) {
	handler, err := New(Config{Kubernetes: fake.NewSimpleClientset(&corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "api-1", Namespace: "dev-cms", Labels: map[string]string{"app.kubernetes.io/name": "api"}},
		Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "api"}, {Name: "sidecar"}}},
	}), Logger: zap.NewNop()})
	if err != nil {
		t.Fatalf("create handler: %v", err)
	}
	handler.getPodLogStream = func(ctx context.Context, namespace, podName string, container string, opts *corev1.PodLogOptions) (io.ReadCloser, error) {
		if namespace != "dev-cms" || podName != "api-1" || container != "api" {
			t.Fatalf("unexpected stream request: ns=%s pod=%s container=%s", namespace, podName, container)
		}
		if opts.Follow || opts.Previous {
			t.Fatalf("unexpected podlog options: %#v", opts)
		}
		return io.NopCloser(strings.NewReader("line1\nline2\n")), nil
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handler.Stream(w, r, "dev-cms")
	}))
	defer server.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	wsURL := strings.Replace(server.URL, "http://", "ws://", 1) + "/api/environments/dev-cms/logs/stream?pod=api-1&follow=false&tail=10"
	u, err := url.Parse(wsURL)
	if err != nil {
		t.Fatalf("parse ws url: %v", err)
	}
	conn, _, err := websocket.Dial(ctx, u.String(), &websocket.DialOptions{HTTPClient: server.Client()})
	if err != nil {
		t.Fatalf("websocket dial failed: %v", err)
	}
	defer func() {
		_ = conn.Close(websocket.StatusNormalClosure, "test complete")
	}()

	decodeMessageType := func(t *testing.T) logMessage {
		t.Helper()
		readCtx, cancel := context.WithTimeout(ctx, time.Second)
		defer cancel()
		_, payload, err := conn.Read(readCtx)
		if err != nil {
			t.Fatalf("read failed: %v", err)
		}
		var msg logMessage
		if err := json.Unmarshal(payload, &msg); err != nil {
			t.Fatalf("decode failed: %v", err)
		}
		return msg
	}

	ready := decodeMessageType(t)
	if ready.Type != "ready" || ready.Container != "api" || ready.Selected != "api" {
		t.Fatalf("unexpected ready message: %#v", ready)
	}
	firstLine := decodeMessageType(t)
	if firstLine.Type != "line" || firstLine.Line != "line1" {
		t.Fatalf("unexpected first line message: %#v", firstLine)
	}
	secondLine := decodeMessageType(t)
	if secondLine.Type != "line" || secondLine.Line != "line2" {
		t.Fatalf("unexpected second line message: %#v", secondLine)
	}
	complete := decodeMessageType(t)
	if complete.Type != "complete" {
		t.Fatalf("unexpected complete message: %#v", complete)
	}

	// ensure scanner closes without errors and no extra unexpected messages
	readCtx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	if _, _, err := conn.Read(readCtx); err == nil {
		t.Fatalf("expected no additional messages")
	}
}
