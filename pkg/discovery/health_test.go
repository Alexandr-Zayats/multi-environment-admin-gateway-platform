package discovery

import (
	"testing"
	"time"

	"github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/environment"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestHealthAggregationHealthy(t *testing.T) {
	discovery := NewHealthDiscovery(nil, HealthDiscoveryOptions{})
	discovery.namespaces["dev"] = &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "dev"}}
	discovery.pods["dev"] = map[string]*corev1.Pod{
		"api": readyPod("api", "dev"),
	}
	discovery.deployments["dev"] = map[string]*appsv1.Deployment{
		"api": deployment("api", "dev", 2, 2),
	}
	discovery.services["dev"] = map[string]*corev1.Service{
		"api": service("api", "dev"),
	}
	discovery.endpoints["dev"] = map[string]*corev1.Endpoints{
		"api": endpoint("api", "dev", "10.0.0.10"),
	}
	discovery.ingresses["dev"] = map[string]*networkingv1.Ingress{
		"api": ingress("api", "dev", true),
	}

	health := discovery.Health("dev")

	if health.Status != environment.HealthStatusHealthy {
		t.Fatalf("expected healthy, got %s: %s", health.Status, health.Message)
	}
	if health.Components["pods"].Ready != 1 || health.Components["deployments"].Ready != 1 {
		t.Fatalf("unexpected components: %#v", health.Components)
	}
}

func TestHealthAggregationTraefikIngressWithoutLoadBalancerStaysHealthy(t *testing.T) {
	discovery := NewHealthDiscovery(nil, HealthDiscoveryOptions{})
	discovery.namespaces["kan"] = &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "kan"}}
	discovery.pods["kan"] = map[string]*corev1.Pod{"api": readyPod("api", "kan")}
	discovery.deployments["kan"] = map[string]*appsv1.Deployment{"api": deployment("api", "kan", 1, 1)}
	// Traefik does not publish a load balancer address to the Ingress status.
	discovery.ingresses["kan"] = map[string]*networkingv1.Ingress{
		"api": classedIngress("api", "kan", "traefik"),
	}

	health := discovery.Health("kan")

	if health.Status != environment.HealthStatusHealthy {
		t.Fatalf("expected Traefik ingress without LB address to be healthy, got %s: %s", health.Status, health.Message)
	}
	if ing := health.Components["ingresses"]; ing.Total != 1 || ing.Ready != 1 || len(ing.Warnings) != 0 {
		t.Fatalf("expected Traefik ingress counted ready with no warnings, got %#v", ing)
	}
}

func TestHealthAggregationALBIngressWithoutLoadBalancerDegrades(t *testing.T) {
	discovery := NewHealthDiscovery(nil, HealthDiscoveryOptions{})
	discovery.namespaces["dev"] = &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "dev"}}
	discovery.pods["dev"] = map[string]*corev1.Pod{"api": readyPod("api", "dev")}
	discovery.deployments["dev"] = map[string]*appsv1.Deployment{"api": deployment("api", "dev", 1, 1)}
	// ALB is expected to publish a load balancer address; its absence is a degradation.
	discovery.ingresses["dev"] = map[string]*networkingv1.Ingress{
		"api": classedIngress("api", "dev", "alb"),
	}

	health := discovery.Health("dev")

	if health.Status != environment.HealthStatusDegraded {
		t.Fatalf("expected ALB ingress without LB address to be degraded, got %s: %s", health.Status, health.Message)
	}
	if ing := health.Components["ingresses"]; ing.Ready != 0 || len(ing.Warnings) == 0 {
		t.Fatalf("expected ALB ingress warning, got %#v", ing)
	}
}

func TestHealthAggregationFailedOnCrashLoop(t *testing.T) {
	discovery := NewHealthDiscovery(nil, HealthDiscoveryOptions{})
	discovery.namespaces["dev"] = &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "dev"}}
	discovery.pods["dev"] = map[string]*corev1.Pod{
		"api": waitingPod("api", "dev", "CrashLoopBackOff"),
	}
	discovery.deployments["dev"] = map[string]*appsv1.Deployment{
		"api": deployment("api", "dev", 1, 0),
	}

	health := discovery.Health("dev")

	if health.Status != environment.HealthStatusFailed {
		t.Fatalf("expected failed, got %s", health.Status)
	}
	if health.Components["pods"].Ready != 0 || len(health.Components["pods"].Warnings) == 0 {
		t.Fatalf("expected pod warning, got %#v", health.Components["pods"])
	}
}

func TestHealthAggregationSucceededJobPodDoesNotDegrade(t *testing.T) {
	discovery := NewHealthDiscovery(nil, HealthDiscoveryOptions{})
	discovery.namespaces["dev"] = &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "dev"}}
	discovery.pods["dev"] = map[string]*corev1.Pod{
		"api": readyPod("api", "dev"),
		"job": jobPod("job.auto-accept", "dev", corev1.PodSucceeded),
	}
	discovery.deployments["dev"] = map[string]*appsv1.Deployment{
		"api": deployment("api", "dev", 1, 1),
	}

	health := discovery.Health("dev")

	if health.Status != environment.HealthStatusHealthy {
		t.Fatalf("expected healthy with completed job pod, got %s: %s", health.Status, health.Message)
	}
	if pods := health.Components["pods"]; pods.Total != 1 || pods.Ready != 1 {
		t.Fatalf("expected completed job excluded from workload pod denominator, got %#v", pods)
	}
	if completed := health.Components["completedJobPods"]; completed.Total != 1 || completed.Ready != 1 {
		t.Fatalf("expected completed job pod info component, got %#v", completed)
	}
}

func TestHealthAggregationFailedJobPodDegrades(t *testing.T) {
	discovery := NewHealthDiscovery(nil, HealthDiscoveryOptions{})
	discovery.namespaces["dev"] = &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "dev"}}
	discovery.pods["dev"] = map[string]*corev1.Pod{
		"api": readyPod("api", "dev"),
		"job": jobPod("job.failed", "dev", corev1.PodFailed),
	}
	discovery.deployments["dev"] = map[string]*appsv1.Deployment{
		"api": deployment("api", "dev", 1, 1),
	}

	health := discovery.Health("dev")

	if health.Status != environment.HealthStatusDegraded {
		t.Fatalf("expected degraded with failed job pod, got %s: %s", health.Status, health.Message)
	}
	if pods := health.Components["pods"]; pods.Total != 1 || pods.Ready != 1 {
		t.Fatalf("expected failed job excluded from workload pod denominator, got %#v", pods)
	}
	if failed := health.Components["failedJobPods"]; failed.Total != 1 || len(failed.Warnings) == 0 {
		t.Fatalf("expected failed job warning, got %#v", failed)
	}
}

func TestHealthAggregationRunningDeploymentPodReadyContainers(t *testing.T) {
	component := summarizePods(map[string]*corev1.Pod{
		"api": runningPodWithContainerReadiness("api", "dev", true),
	})

	if component.Total != 1 || component.Ready != 1 || len(component.Warnings) != 0 {
		t.Fatalf("expected running ready pod to count ready, got %#v", component)
	}
}

func TestHealthAggregationRunningDeploymentPodUnreadyContainers(t *testing.T) {
	component := summarizePods(map[string]*corev1.Pod{
		"api": runningPodWithContainerReadiness("api", "dev", false),
	})

	if component.Total != 1 || component.Ready != 0 || len(component.Warnings) == 0 {
		t.Fatalf("expected running unready pod warning, got %#v", component)
	}
}

func TestHealthAggregationTerminatingNamespace(t *testing.T) {
	discovery := NewHealthDiscovery(nil, HealthDiscoveryOptions{})
	deletingAt := metav1.NewTime(time.Now())
	discovery.namespaces["dev"] = &corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{Name: "dev", DeletionTimestamp: &deletingAt},
		Status:     corev1.NamespaceStatus{Phase: corev1.NamespaceTerminating},
	}

	health := discovery.Health("dev")

	if health.Status != environment.HealthStatusTerminating {
		t.Fatalf("expected terminating, got %s", health.Status)
	}
}

func readyPod(name, namespace string) *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace},
		Status: corev1.PodStatus{
			Phase: corev1.PodRunning,
			Conditions: []corev1.PodCondition{
				{Type: corev1.PodReady, Status: corev1.ConditionTrue},
			},
			ContainerStatuses: []corev1.ContainerStatus{
				{Name: "app", Ready: true},
			},
		},
	}
}

func waitingPod(name, namespace, reason string) *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace},
		Status: corev1.PodStatus{
			Phase: corev1.PodRunning,
			Conditions: []corev1.PodCondition{
				{Type: corev1.PodReady, Status: corev1.ConditionFalse},
			},
			ContainerStatuses: []corev1.ContainerStatus{
				{Name: "app", State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: reason}}},
			},
		},
	}
}

func runningPodWithContainerReadiness(name, namespace string, ready bool) *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace},
		Status: corev1.PodStatus{
			Phase: corev1.PodRunning,
			ContainerStatuses: []corev1.ContainerStatus{
				{Name: "app", Ready: ready},
			},
		},
	}
}

func jobPod(name, namespace string, phase corev1.PodPhase) *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: namespace,
			Labels: map[string]string{
				"job-name": name,
			},
			OwnerReferences: []metav1.OwnerReference{
				{Kind: "Job", Name: name},
			},
		},
		Status: corev1.PodStatus{
			Phase: phase,
		},
	}
}

func deployment(name, namespace string, desired, available int32) *appsv1.Deployment {
	return &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace},
		Spec:       appsv1.DeploymentSpec{Replicas: &desired},
		Status:     appsv1.DeploymentStatus{AvailableReplicas: available},
	}
}

func service(name, namespace string) *corev1.Service {
	return &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace},
		Spec: corev1.ServiceSpec{
			Type:      corev1.ServiceTypeClusterIP,
			ClusterIP: "10.0.0.1",
		},
	}
}

func endpoint(name, namespace, ip string) *corev1.Endpoints {
	return &corev1.Endpoints{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace},
		Subsets: []corev1.EndpointSubset{
			{Addresses: []corev1.EndpointAddress{{IP: ip}}},
		},
	}
}

func ingress(name, namespace string, ready bool) *networkingv1.Ingress {
	item := &networkingv1.Ingress{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace}}
	if ready {
		item.Status.LoadBalancer.Ingress = []networkingv1.IngressLoadBalancerIngress{{Hostname: "lb.example.internal"}}
	}
	return item
}

func classedIngress(name, namespace, className string) *networkingv1.Ingress {
	item := &networkingv1.Ingress{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace}}
	item.Spec.IngressClassName = &className
	return item
}
