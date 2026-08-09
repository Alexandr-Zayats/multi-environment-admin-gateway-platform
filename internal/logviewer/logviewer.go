package logviewer

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/audit"
	logging "github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/logging"
	"github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/metrics"
	"github.com/coder/websocket"
	"go.uber.org/zap"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	kubernetes "k8s.io/client-go/kubernetes"
)

type Handler struct {
	k8s             kubernetes.Interface
	logger          *zap.Logger
	audit           audit.Emitter
	getPodLogStream func(ctx context.Context, namespace, podName string, container string, opts *corev1.PodLogOptions) (io.ReadCloser, error)
}

type Config struct {
	Kubernetes kubernetes.Interface
	Logger     *zap.Logger
	Audit      audit.Emitter
}

type PodSummary struct {
	Name       string             `json:"name"`
	Namespace  string             `json:"namespace"`
	Phase      string             `json:"phase"`
	Labels     map[string]string  `json:"labels"`
	Containers []ContainerSummary `json:"containers"`
}

type ContainerSummary struct {
	Name     string `json:"name"`
	Ready    bool   `json:"ready"`
	Restarts int32  `json:"restarts"`
}

type logMessage struct {
	Type      string `json:"type"`
	Pod       string `json:"pod,omitempty"`
	Container string `json:"container,omitempty"`
	Selected  string `json:"selected_container,omitempty"`
	Line      string `json:"line,omitempty"`
	Message   string `json:"message,omitempty"`
}

type streamSelection struct {
	pods        []corev1.Pod
	container   string
	tailLines   int64
	follow      bool
	previous    bool
	containerCt int
}

func New(cfg Config) (*Handler, error) {
	if cfg.Kubernetes == nil {
		return nil, fmt.Errorf("kubernetes client is required")
	}
	logger := cfg.Logger
	if logger == nil {
		logger = zap.NewNop()
	}
	return &Handler{
		k8s:    cfg.Kubernetes,
		logger: logger,
		audit:  cfg.Audit,
		getPodLogStream: func(ctx context.Context, namespace, podName string, container string, opts *corev1.PodLogOptions) (io.ReadCloser, error) {
			return cfg.Kubernetes.CoreV1().Pods(namespace).GetLogs(podName, opts).Stream(ctx)
		},
	}, nil
}

func (h *Handler) ListPods(w http.ResponseWriter, r *http.Request, namespace string) {
	logger := logging.FromRequest(r, h.logger).Named("logviewer")
	pods, err := h.k8s.CoreV1().Pods(namespace).List(r.Context(), metav1.ListOptions{})
	if apierrors.IsNotFound(err) {
		http.Error(w, `{"error":"namespace not found"}`, http.StatusNotFound)
		return
	}
	if isForbiddenError(err) {
		logger.Warn("kubernetes pod list forbidden — check service account permissions", zap.String("namespace", namespace), zap.Error(err))
		http.Error(w, `{"error":"forbidden: gateway service account lacks pods/list permission for this namespace"}`, http.StatusForbidden)
		return
	}
	if err != nil {
		logger.Warn("failed to list pods", zap.String("namespace", namespace), zap.Error(err))
		http.Error(w, `{"error":"failed to list pods"}`, http.StatusBadGateway)
		return
	}

	out := make([]PodSummary, 0, len(pods.Items))
	for _, pod := range pods.Items {
		out = append(out, summarizePod(pod))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(out)
}

func (h *Handler) Stream(w http.ResponseWriter, r *http.Request, namespace string) {
	logger := logging.FromRequest(r, h.logger).Named("logviewer")
	if strings.EqualFold(r.URL.Query().Get("probe"), "true") {
		h.Probe(w, r, namespace)
		return
	}

	selection, err := h.resolveStreamSelection(r.Context(), namespace, r)
	if err != nil {
		logger.Warn("logs websocket selection failed", zap.String("namespace", namespace), zap.Error(err))
		status := probeErrorStatus(err)
		http.Error(w, fmt.Sprintf(`{"error":%q}`, err.Error()), status)
		return
	}
	if len(selection.pods) == 0 || selection.containerCt == 0 {
		logger.Warn("logs websocket has no pods or containers", zap.String("namespace", namespace), zap.Int("pods", len(selection.pods)), zap.Int("containers", selection.containerCt))
		http.Error(w, `{"error":"no pods selected"}`, http.StatusNotFound)
		return
	}

	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		InsecureSkipVerify: true,
		// Disable per-message compression: ALB and nginx proxies can strip or
		// mangle the Sec-WebSocket-Extensions header, causing the upgrade
		// handshake to fail when compression is negotiated.
		CompressionMode: websocket.CompressionDisabled,
	})
	if err != nil {
		logger.Warn("logs websocket accept failed", zap.String("namespace", namespace), zap.Error(err))
		return
	}
	logger.Info("logs websocket open", zap.String("namespace", namespace), zap.String("pod", r.URL.Query().Get("pod")), zap.String("container", r.URL.Query().Get("container")))
	metrics.UpdateProxyWebsocketConnections(namespace, "logs", 1)
	defer func() {
		logger.Info("logs websocket close", zap.String("namespace", namespace), zap.String("pod", r.URL.Query().Get("pod")), zap.String("container", r.URL.Query().Get("container")))
		metrics.UpdateProxyWebsocketConnections(namespace, "logs", -1)
		_ = conn.Close(websocket.StatusNormalClosure, "stream ended")
	}()

	ctx := conn.CloseRead(r.Context())
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var writeMu sync.Mutex
	go keepLogWebSocketAlive(ctx, cancel, conn, &writeMu, logger, namespace)

	var wg sync.WaitGroup
	for _, pod := range selection.pods {
		containers := selectedContainers(pod, selection.container)
		for _, container := range containers {
			wg.Add(1)
			go func(p corev1.Pod, c string) {
				defer wg.Done()
				h.streamContainerLogs(ctx, conn, &writeMu, namespace, p.Name, c, selection.tailLines, selection.follow, selection.previous)
			}(pod, container)
		}
	}
	wg.Wait()
	_ = writeWS(ctx, conn, &writeMu, logMessage{Type: "complete", Message: "log stream completed"})
}

func keepLogWebSocketAlive(ctx context.Context, cancel context.CancelFunc, conn *websocket.Conn, writeMu *sync.Mutex, logger *zap.Logger, namespace string) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			pingCtx, pingCancel := context.WithTimeout(ctx, 10*time.Second)
			writeMu.Lock()
			err := conn.Ping(pingCtx)
			writeMu.Unlock()
			pingCancel()
			if err != nil {
				logger.Warn("logs websocket ping failed", zap.String("namespace", namespace), zap.Error(err))
				cancel()
				return
			}
		}
	}
}

func (h *Handler) Probe(w http.ResponseWriter, r *http.Request, namespace string) {
	logger := logging.FromRequest(r, h.logger).Named("logviewer")
	selection, err := h.resolveStreamSelection(r.Context(), namespace, r)
	if err != nil {
		status := probeErrorStatus(err)
		logger.Warn("logs websocket probe failed", zap.String("namespace", namespace), zap.Error(err), zap.Int("status", status))
		http.Error(w, fmt.Sprintf(`{"error":%q}`, err.Error()), status)
		return
	}
	if len(selection.pods) == 0 || selection.containerCt == 0 {
		logger.Warn("logs websocket probe found no pods or containers", zap.String("namespace", namespace), zap.Int("pods", len(selection.pods)), zap.Int("containers", selection.containerCt))
		http.Error(w, `{"error":"no pods selected"}`, http.StatusNotFound)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) streamContainerLogs(ctx context.Context, conn *websocket.Conn, writeMu *sync.Mutex, namespace, podName, container string, tailLines int64, follow, previous bool) {
	opts := &corev1.PodLogOptions{
		Container:  container,
		Follow:     follow,
		Previous:   previous,
		Timestamps: true,
		TailLines:  &tailLines,
	}
	stream, err := h.getPodLogStream(ctx, namespace, podName, container, opts)
	if err != nil {
		h.logger.Warn("kubernetes pods/log stream failed", zap.String("namespace", namespace), zap.String("pod", podName), zap.String("container", container), zap.Error(err))
		_ = writeWS(ctx, conn, writeMu, logMessage{Type: "error", Pod: podName, Container: container, Message: err.Error()})
		return
	}
	defer stream.Close()

	if err := writeWS(ctx, conn, writeMu, logMessage{Type: "ready", Pod: podName, Container: container, Selected: container, Message: "stream established"}); err != nil {
		h.logger.Warn("logs websocket ready event failed", zap.String("namespace", namespace), zap.String("pod", podName), zap.String("container", container), zap.Error(err))
		return
	}

	scanner := bufio.NewScanner(stream)
	buffer := make([]byte, 0, 64*1024)
	scanner.Buffer(buffer, 1024*1024)
	for scanner.Scan() {
		if err := writeWS(ctx, conn, writeMu, logMessage{Type: "line", Pod: podName, Container: container, Line: scanner.Text()}); err != nil {
			h.logger.Warn("logs websocket stream copy failed", zap.String("namespace", namespace), zap.String("pod", podName), zap.String("container", container), zap.Error(err))
			return
		}
	}
	if err := scanner.Err(); err != nil && err != io.EOF {
		h.logger.Warn("kubernetes pods/log scanner failed", zap.String("namespace", namespace), zap.String("pod", podName), zap.String("container", container), zap.Error(err))
		_ = writeWS(ctx, conn, writeMu, logMessage{Type: "error", Pod: podName, Container: container, Message: err.Error()})
	}
}

func (h *Handler) resolveStreamSelection(ctx context.Context, namespace string, r *http.Request) (streamSelection, error) {
	pods, err := h.resolvePods(ctx, namespace, r.URL.Query().Get("pod"))
	if err != nil {
		return streamSelection{}, err
	}

	containerName := strings.TrimSpace(r.URL.Query().Get("container"))
	containerCount := 0
	for _, pod := range pods {
		containerCount += len(selectedContainers(pod, containerName))
	}

	return streamSelection{
		pods:        pods,
		container:   containerName,
		tailLines:   parseTailLines(r.URL.Query().Get("tail")),
		follow:      parseBoolDefault(r.URL.Query().Get("follow"), true),
		previous:    parseBoolDefault(r.URL.Query().Get("previous"), false),
		containerCt: containerCount,
	}, nil
}

func (h *Handler) resolvePods(ctx context.Context, namespace, rawPods string) ([]corev1.Pod, error) {
	podNames := splitCSV(rawPods)
	if len(podNames) > 0 {
		pods := make([]corev1.Pod, 0, len(podNames))
		for _, name := range podNames {
			pod, err := h.k8s.CoreV1().Pods(namespace).Get(ctx, name, metav1.GetOptions{})
			if err != nil {
				return nil, fmt.Errorf("pod %s unavailable: %w", name, err)
			}
			pods = append(pods, *pod)
		}
		return pods, nil
	}

	pods, err := h.k8s.CoreV1().Pods(namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	out := make([]corev1.Pod, 0, len(pods.Items))
	for _, pod := range pods.Items {
		if pod.Status.Phase == corev1.PodSucceeded || pod.Status.Phase == corev1.PodFailed {
			continue
		}
		out = append(out, pod)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func summarizePod(pod corev1.Pod) PodSummary {
	statusByContainer := map[string]corev1.ContainerStatus{}
	for _, status := range pod.Status.ContainerStatuses {
		statusByContainer[status.Name] = status
	}
	containers := make([]ContainerSummary, 0, len(pod.Spec.Containers))
	for _, container := range pod.Spec.Containers {
		status := statusByContainer[container.Name]
		containers = append(containers, ContainerSummary{
			Name:     container.Name,
			Ready:    status.Ready,
			Restarts: status.RestartCount,
		})
	}
	return PodSummary{
		Name:       pod.Name,
		Namespace:  pod.Namespace,
		Phase:      string(pod.Status.Phase),
		Labels:     copyMap(pod.Labels),
		Containers: containers,
	}
}

func selectedContainers(pod corev1.Pod, requested string) []string {
	requested = strings.TrimSpace(requested)
	if requested != "" {
		return []string{requested}
	}
	if appName, ok := pod.Labels["app.kubernetes.io/name"]; ok {
		for _, container := range pod.Spec.Containers {
			if container.Name == appName {
				return []string{container.Name}
			}
		}
	}
	if len(pod.Spec.Containers) == 0 {
		return nil
	}
	return []string{pod.Spec.Containers[len(pod.Spec.Containers)-1].Name}
}

// isForbiddenError returns true when err (or any error in its chain) is a
// Kubernetes Forbidden status error — i.e., the gateway's ServiceAccount lacks
// the required RBAC permissions for the requested resource.
func isForbiddenError(err error) bool {
	if err == nil {
		return false
	}
	var statusErr *apierrors.StatusError
	if errors.As(err, &statusErr) {
		return apierrors.IsForbidden(statusErr)
	}
	return apierrors.IsForbidden(err)
}

// probeErrorStatus maps a pod-resolution error to an appropriate HTTP status
// code so the frontend can distinguish between access-denied and transient
// backend failures without running reconnect loops on permanent errors.
func probeErrorStatus(err error) int {
	if isForbiddenError(err) {
		return http.StatusForbidden
	}
	if strings.Contains(err.Error(), "unavailable") {
		return http.StatusNotFound
	}
	return http.StatusBadGateway
}

func writeWS(ctx context.Context, conn *websocket.Conn, mu *sync.Mutex, message logMessage) error {
	payload, err := json.Marshal(message)
	if err != nil {
		return err
	}
	if mu != nil {
		mu.Lock()
		defer mu.Unlock()
	}
	writeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return conn.Write(writeCtx, websocket.MessageText, payload)
}

func parseTailLines(raw string) int64 {
	if raw == "" {
		return 200
	}
	value, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || value <= 0 {
		return 200
	}
	if value > 5000 {
		return 5000
	}
	return value
}

func parseBoolDefault(raw string, fallback bool) bool {
	if raw == "" {
		return fallback
	}
	value, err := strconv.ParseBool(raw)
	if err != nil {
		return fallback
	}
	return value
}

func splitCSV(raw string) []string {
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part != "" {
			out = append(out, part)
		}
	}
	return out
}

func copyMap(in map[string]string) map[string]string {
	out := make(map[string]string, len(in))
	for key, value := range in {
		out[key] = value
	}
	return out
}
