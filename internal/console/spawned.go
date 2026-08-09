package console

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"time"

	sessionstore "github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/session"
	"go.uber.org/zap"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/fields"
	kubernetes "k8s.io/client-go/kubernetes"
)

// Instance is a spawned UI pod for one environment.
type Instance struct {
	Environment string
	Namespace   string
	Deployment  string
	Service     string
	Host        string
	Port        int32
	LastAccess  time.Time
}

// SpawnedBase contains common lifecycle state and helpers for spawned consoles.
type SpawnedBase struct {
	K8s                 kubernetes.Interface
	Logger              *zap.Logger
	SessionStore        sessionstore.Store
	Instances           map[string]*Instance
	InstanceMu          sync.RWMutex
	SessionTTL          time.Duration
	IdleTimeout         time.Duration
	CleanupInterval     time.Duration
	ReadinessTimeout    time.Duration
	TerminationTimeout  time.Duration
	SessionPrefix       string
	ReadyErrorPrefix    string
	LogReadyDiagnostics bool
}

// Start runs the background cleanup loop.
func (b *SpawnedBase) Start(ctx context.Context, cleanup func(context.Context)) {
	ticker := time.NewTicker(b.CleanupInterval)
	go func() {
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				cleanup(ctx)
			}
		}
	}()
}

// WaitForReady polls a Deployment until ReadyReplicas >= 1.
func (b *SpawnedBase) WaitForReady(ctx context.Context, namespace, name string) error {
	deadline, cancel := context.WithTimeout(ctx, b.ReadinessTimeout)
	defer cancel()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-deadline.Done():
			if b.LogReadyDiagnostics {
				b.logReadyDiagnostics(namespace, name)
			}
			return fmt.Errorf("%s instance not ready: %w", b.readyErrorPrefix(), deadline.Err())
		case <-ticker.C:
			d, err := b.K8s.AppsV1().Deployments(namespace).Get(deadline, name, metav1.GetOptions{})
			if err != nil {
				if apierrors.IsNotFound(err) {
					continue
				}
				return err
			}
			if d.Status.ReadyReplicas >= 1 {
				return nil
			}
		}
	}
}

// DeleteInstance removes the spawned Deployment and Service.
func (b *SpawnedBase) DeleteInstance(ctx context.Context, ns, deployment, svc string) error {
	if err := b.K8s.AppsV1().Deployments(ns).Delete(ctx, deployment, metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
		return err
	}
	if err := b.K8s.CoreV1().Services(ns).Delete(ctx, svc, metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
		return err
	}
	return nil
}

// TouchInstance updates last access time for an instance.
func (b *SpawnedBase) TouchInstance(envName string, now time.Time) {
	b.InstanceMu.Lock()
	defer b.InstanceMu.Unlock()
	if inst, ok := b.Instances[envName]; ok {
		inst.LastAccess = now
	}
}

// GetInstance returns an instance by environment name.
func (b *SpawnedBase) GetInstance(envName string) (*Instance, bool) {
	b.InstanceMu.RLock()
	defer b.InstanceMu.RUnlock()
	inst, ok := b.Instances[envName]
	return inst, ok
}

// SetInstance stores an instance by environment name.
func (b *SpawnedBase) SetInstance(envName string, inst *Instance) {
	b.InstanceMu.Lock()
	defer b.InstanceMu.Unlock()
	b.Instances[envName] = inst
}

// HasActiveSession returns true if a non-expired session exists for envName.
func (b *SpawnedBase) HasActiveSession(envName, sessionPrefix string, now time.Time) bool {
	sessions, err := b.SessionStore.List(context.Background(), sessionPrefix)
	if err != nil {
		b.warn("failed to list console sessions", zap.Error(err))
		return true
	}
	for key, payload := range sessions {
		var stored spawnedSession
		if err := json.Unmarshal(payload, &stored); err != nil || now.After(stored.ExpiresAt) {
			_ = b.SessionStore.Delete(context.Background(), key)
			continue
		}
		if stored.Environment == envName {
			return true
		}
	}
	return false
}

// CleanupExpiredSessions removes expired or invalid sessions.
func (b *SpawnedBase) CleanupExpiredSessions(sessionPrefix string, now time.Time) {
	sessions, err := b.SessionStore.List(context.Background(), sessionPrefix)
	if err != nil {
		b.warn("failed to cleanup console sessions", zap.Error(err))
		return
	}
	for key, payload := range sessions {
		var stored spawnedSession
		if err := json.Unmarshal(payload, &stored); err != nil || now.After(stored.ExpiresAt) {
			_ = b.SessionStore.Delete(context.Background(), key)
		}
	}
}

// ActiveInstanceCount returns the number of tracked spawned instances.
func (b *SpawnedBase) ActiveInstanceCount() int {
	b.InstanceMu.RLock()
	defer b.InstanceMu.RUnlock()
	return len(b.Instances)
}

// ActiveSessionCount returns the number of non-expired sessions.
func (b *SpawnedBase) ActiveSessionCount(sessionPrefix ...string) int {
	now := time.Now()
	active := 0
	prefix := b.sessionPrefix(sessionPrefix...)
	sessions, err := b.SessionStore.List(context.Background(), prefix)
	if err != nil {
		b.warn("failed to list console sessions", zap.Error(err))
		return 0
	}
	for key, payload := range sessions {
		var stored spawnedSession
		if err := json.Unmarshal(payload, &stored); err != nil || now.After(stored.ExpiresAt) {
			_ = b.SessionStore.Delete(context.Background(), key)
			continue
		}
		active++
	}
	return active
}

func (b *SpawnedBase) sessionPrefix(sessionPrefix ...string) string {
	if len(sessionPrefix) > 0 {
		return sessionPrefix[0]
	}
	return b.SessionPrefix
}

func (b *SpawnedBase) readyErrorPrefix() string {
	if b.ReadyErrorPrefix != "" {
		return b.ReadyErrorPrefix
	}
	return "console"
}

func (b *SpawnedBase) logReadyDiagnostics(namespace, name string) {
	logger := b.Logger
	if logger == nil {
		logger = zap.NewNop()
	}
	d, err := b.K8s.AppsV1().Deployments(namespace).Get(context.Background(), name, metav1.GetOptions{})
	if err != nil {
		return
	}
	logger.Error(b.readyErrorPrefix()+" instance not ready before timeout",
		zap.String("namespace", namespace),
		zap.String("deployment", name),
		zap.Int32("desired_replicas", derefInt32(d.Spec.Replicas, 0)),
		zap.Int32("ready_replicas", d.Status.ReadyReplicas),
		zap.Int32("unavailable_replicas", d.Status.UnavailableReplicas),
	)
	for _, condition := range d.Status.Conditions {
		logger.Error(b.readyErrorPrefix()+" deployment condition",
			zap.String("namespace", namespace),
			zap.String("deployment", name),
			zap.String("type", string(condition.Type)),
			zap.String("status", string(condition.Status)),
			zap.String("reason", condition.Reason),
			zap.String("message", condition.Message),
		)
	}

	selector, err := metav1.LabelSelectorAsSelector(d.Spec.Selector)
	if err != nil {
		return
	}
	pods, err := b.K8s.CoreV1().Pods(namespace).List(context.Background(), metav1.ListOptions{LabelSelector: selector.String()})
	if err != nil {
		return
	}
	for _, pod := range pods.Items {
		logger.Error(b.readyErrorPrefix()+" pod state",
			zap.String("pod", pod.Name),
			zap.String("namespace", pod.Namespace),
			zap.String("phase", string(pod.Status.Phase)),
			zap.Int("container_count", len(pod.Spec.Containers)),
		)
		for _, condition := range pod.Status.Conditions {
			logger.Error(b.readyErrorPrefix()+" pod condition",
				zap.String("pod", pod.Name),
				zap.String("namespace", pod.Namespace),
				zap.String("type", string(condition.Type)),
				zap.String("status", string(condition.Status)),
				zap.String("reason", condition.Reason),
				zap.String("message", condition.Message),
			)
		}
		for _, status := range pod.Status.InitContainerStatuses {
			b.logContainerStatus(logger, "init container", pod.Namespace, pod.Name, status)
		}
		for _, status := range pod.Status.ContainerStatuses {
			b.logContainerStatus(logger, "container", pod.Namespace, pod.Name, status)
		}
		b.logPodEvents(logger, pod.Namespace, pod.Name)
	}
}

func (b *SpawnedBase) logContainerStatus(logger *zap.Logger, containerKind, namespace, podName string, status corev1.ContainerStatus) {
	fields := []zap.Field{
		zap.String("pod", podName),
		zap.String("namespace", namespace),
		zap.String("container", status.Name),
		zap.Bool("ready", status.Ready),
		zap.Int32("restart_count", status.RestartCount),
		zap.String("image", status.Image),
	}
	if status.State.Waiting != nil {
		fields = append(fields,
			zap.String("state", "waiting"),
			zap.String("reason", status.State.Waiting.Reason),
			zap.String("message", status.State.Waiting.Message),
		)
	}
	if status.State.Terminated != nil {
		fields = append(fields,
			zap.String("state", "terminated"),
			zap.String("reason", status.State.Terminated.Reason),
			zap.String("message", status.State.Terminated.Message),
			zap.Int32("exit_code", status.State.Terminated.ExitCode),
		)
	}
	if status.State.Running != nil {
		fields = append(fields, zap.String("state", "running"))
	}
	if status.LastTerminationState.Terminated != nil {
		fields = append(fields,
			zap.String("last_terminated_reason", status.LastTerminationState.Terminated.Reason),
			zap.String("last_terminated_message", status.LastTerminationState.Terminated.Message),
			zap.Int32("last_exit_code", status.LastTerminationState.Terminated.ExitCode),
		)
	}
	logger.Error(b.readyErrorPrefix()+" "+containerKind+" state", fields...)
}

func (b *SpawnedBase) logPodEvents(logger *zap.Logger, namespace, podName string) {
	selector := fields.AndSelectors(
		fields.OneTermEqualSelector("involvedObject.kind", "Pod"),
		fields.OneTermEqualSelector("involvedObject.name", podName),
	).String()
	events, err := b.K8s.CoreV1().Events(namespace).List(context.Background(), metav1.ListOptions{FieldSelector: selector})
	if err != nil {
		return
	}
	start := 0
	if len(events.Items) > 5 {
		start = len(events.Items) - 5
	}
	for _, event := range events.Items[start:] {
		logger.Error(b.readyErrorPrefix()+" pod event",
			zap.String("pod", podName),
			zap.String("namespace", namespace),
			zap.String("type", event.Type),
			zap.String("reason", event.Reason),
			zap.String("message", event.Message),
			zap.Int32("count", event.Count),
			zap.Time("last_timestamp", event.LastTimestamp.Time),
		)
	}
}

func (b *SpawnedBase) warn(msg string, fields ...zap.Field) {
	if b.Logger != nil {
		b.Logger.Warn(msg, fields...)
	}
}

func derefInt32(v *int32, def int32) int32 {
	if v == nil {
		return def
	}
	return *v
}

type spawnedSession struct {
	Environment string    `json:"environment"`
	ExpiresAt   time.Time `json:"expiresAt"`
}
