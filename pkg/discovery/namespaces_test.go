package discovery

import (
	"context"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

func TestNamespaceDiscoveryFiltersByEnvironmentLabel(t *testing.T) {
	client := fake.NewSimpleClientset(
		&corev1.Namespace{
			ObjectMeta: metav1.ObjectMeta{
				Name:   "env-enabled",
				Labels: map[string]string{"envpilot.io/environment": "true"},
			},
		},
		&corev1.Namespace{
			ObjectMeta: metav1.ObjectMeta{
				Name:   "env-disabled",
				Labels: map[string]string{"envpilot.io/environment": "false"},
			},
		},
	)

	disc := NewNamespaceDiscovery(client, ListOptions{
		SyncTimeout: time.Second,
	})
	ctx, cancel := context.WithTimeout(context.Background(), time.Second*5)
	t.Cleanup(cancel)

	if err := disc.Start(ctx); err != nil {
		t.Fatalf("start discovery: %v", err)
	}

	got := disc.List()
	if len(got) != 1 {
		t.Fatalf("expected 1 discovered environment, got %d", len(got))
	}
	if got[0].Name != "env-enabled" {
		t.Fatalf("expected discovered namespace env-enabled, got %s", got[0].Name)
	}
}

func TestNamespaceDiscoveryHandlesAddUpdateAndDeleteEvents(t *testing.T) {
	client := fake.NewSimpleClientset()
	disc := NewNamespaceDiscovery(client, ListOptions{
		SyncTimeout: time.Second,
	})
	ctx, cancel := context.WithTimeout(context.Background(), time.Second*5)
	t.Cleanup(cancel)

	if err := disc.Start(ctx); err != nil {
		t.Fatalf("start discovery: %v", err)
	}

	ns := &corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{
			Name:   "test-environment",
			Labels: map[string]string{"envpilot.io/environment": "true"},
		},
	}
	if _, err := client.CoreV1().Namespaces().Create(ctx, ns, metav1.CreateOptions{}); err != nil {
		t.Fatalf("create namespace: %v", err)
	}

	if !waitForCondition(ctx, time.Second, func() bool {
		envs := disc.List()
		return len(envs) == 1 && envs[0].Name == "test-environment"
	}) {
		t.Fatalf("expected environment to be discovered after add")
	}

	ns.Annotations = map[string]string{"owner": "platform"}
	if _, err := client.CoreV1().Namespaces().Update(ctx, ns, metav1.UpdateOptions{}); err != nil {
		t.Fatalf("update namespace: %v", err)
	}

	if !waitForCondition(ctx, time.Second, func() bool {
		envs := disc.List()
		if len(envs) != 1 {
			return false
		}
		return envs[0].Annotations["owner"] == "platform"
	}) {
		t.Fatalf("expected discovered environment annotations to be updated")
	}

	if err := client.CoreV1().Namespaces().Delete(ctx, "test-environment", metav1.DeleteOptions{}); err != nil {
		t.Fatalf("delete namespace: %v", err)
	}

	if !waitForCondition(ctx, time.Second, func() bool {
		return len(disc.List()) == 0
	}) {
		t.Fatalf("expected environment to be removed after delete")
	}
}

func waitForCondition(ctx context.Context, timeout time.Duration, condition func() bool) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if condition() {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(10 * time.Millisecond):
		}
	}
	return false
}

func TestToEnvironmentIgnoresMissingLabel(t *testing.T) {
	ns := &corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{
			Name:   "plain-namespace",
			Labels: map[string]string{},
		},
	}
	if _, ok := toEnvironment(ns, DefaultEnvironmentNamespaceLabel); ok {
		t.Fatalf("expected namespace without label to be ignored")
	}
}
