package discovery

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/environment"
	"go.uber.org/zap"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	"k8s.io/client-go/informers"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/cache"
)

type HealthDiscovery struct {
	namespaceInformer  cache.SharedIndexInformer
	podInformer        cache.SharedIndexInformer
	deploymentInformer cache.SharedIndexInformer
	serviceInformer    cache.SharedIndexInformer
	endpointInformer   cache.SharedIndexInformer
	ingressInformer    cache.SharedIndexInformer
	mu                 sync.RWMutex
	namespaces         map[string]*corev1.Namespace
	pods               map[string]map[string]*corev1.Pod
	deployments        map[string]map[string]*appsv1.Deployment
	services           map[string]map[string]*corev1.Service
	endpoints          map[string]map[string]*corev1.Endpoints
	ingresses          map[string]map[string]*networkingv1.Ingress
	environmentLookup  func(string) bool
	SyncTimeout        time.Duration
	logger             *zap.Logger
}

type HealthDiscoveryOptions struct {
	SyncTimeout       time.Duration
	EnvironmentLookup func(string) bool
	Logger            *zap.Logger
}

func NewHealthDiscovery(client kubernetes.Interface, opts HealthDiscoveryOptions) *HealthDiscovery {
	syncTimeout := DefaultCacheSyncTimeout
	if opts.SyncTimeout > 0 {
		syncTimeout = opts.SyncTimeout
	}

	factory := informers.NewSharedInformerFactory(client, 0)

	return &HealthDiscovery{
		namespaceInformer:  factory.Core().V1().Namespaces().Informer(),
		podInformer:        factory.Core().V1().Pods().Informer(),
		deploymentInformer: factory.Apps().V1().Deployments().Informer(),
		serviceInformer:    factory.Core().V1().Services().Informer(),
		endpointInformer:   factory.Core().V1().Endpoints().Informer(),
		ingressInformer:    factory.Networking().V1().Ingresses().Informer(),
		namespaces:         map[string]*corev1.Namespace{},
		pods:               map[string]map[string]*corev1.Pod{},
		deployments:        map[string]map[string]*appsv1.Deployment{},
		services:           map[string]map[string]*corev1.Service{},
		endpoints:          map[string]map[string]*corev1.Endpoints{},
		ingresses:          map[string]map[string]*networkingv1.Ingress{},
		environmentLookup:  opts.EnvironmentLookup,
		SyncTimeout:        syncTimeout,
		logger:             configuredLogger(opts.Logger),
	}
}

func (d *HealthDiscovery) Start(ctx context.Context) error {
	d.logger.Info("starting health discovery", zap.Duration("sync_timeout", d.SyncTimeout))

	// AddEventHandler returns (registration, error); errors only occur when the
	// informer is already stopped, which cannot happen here during Start.
	_, _ = d.namespaceInformer.AddEventHandler(d.handlers(d.setNamespace, d.deleteNamespace))
	_, _ = d.podInformer.AddEventHandler(d.handlers(d.setPod, d.deletePod))
	_, _ = d.deploymentInformer.AddEventHandler(d.handlers(d.setDeployment, d.deleteDeployment))
	_, _ = d.serviceInformer.AddEventHandler(d.handlers(d.setService, d.deleteService))
	_, _ = d.endpointInformer.AddEventHandler(d.handlers(d.setEndpoint, d.deleteEndpoint))
	_, _ = d.ingressInformer.AddEventHandler(d.handlers(d.setIngress, d.deleteIngress))

	stopCh := make(chan struct{})
	go func() {
		<-ctx.Done()
		close(stopCh)
	}()

	informersToRun := []cache.SharedIndexInformer{
		d.namespaceInformer,
		d.podInformer,
		d.deploymentInformer,
		d.serviceInformer,
		d.endpointInformer,
		d.ingressInformer,
	}
	for _, informer := range informersToRun {
		go informer.Run(stopCh)
	}

	syncFns := make([]cache.InformerSynced, 0, len(informersToRun))
	for _, informer := range informersToRun {
		syncFns = append(syncFns, informer.HasSynced)
	}

	select {
	case ok := <-waitForCacheSync(stopCh, syncFns...):
		if !ok {
			d.logger.Warn("health informer sync failed")
			return fmt.Errorf("health informers failed to sync")
		}
		d.logger.Info("health discovery synced")
		return nil
	case <-time.After(d.SyncTimeout):
		d.logger.Warn("health discovery timed out waiting for cache sync", zap.Duration("timeout", d.SyncTimeout))
		return fmt.Errorf("health informer sync timeout after %s", d.SyncTimeout)
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (d *HealthDiscovery) ListHealth(environments []environment.Environment) []environment.EnvironmentHealth {
	out := make([]environment.EnvironmentHealth, 0, len(environments))
	for _, env := range environments {
		out = append(out, d.Health(env.Name))
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Environment < out[j].Environment
	})
	return out
}

func (d *HealthDiscovery) Health(environmentName string) environment.EnvironmentHealth {
	now := time.Now().UTC()
	if environmentName == "" {
		return environment.EnvironmentHealth{
			Status:     environment.HealthStatusFailed,
			Message:    "environment name is empty",
			Components: map[string]environment.HealthComponent{},
			UpdatedAt:  now,
		}
	}

	d.mu.RLock()
	namespace := cloneNamespace(d.namespaces[environmentName])
	pods := clonePodMap(d.pods[environmentName])
	deployments := cloneDeploymentMap(d.deployments[environmentName])
	services := cloneServiceMap(d.services[environmentName])
	endpoints := cloneEndpointMap(d.endpoints[environmentName])
	ingresses := cloneIngressMap(d.ingresses[environmentName])
	d.mu.RUnlock()

	components := map[string]environment.HealthComponent{
		"pods":             summarizePods(pods),
		"completedJobPods": summarizeJobPods(pods, corev1.PodSucceeded),
		"failedJobPods":    summarizeJobPods(pods, corev1.PodFailed),
		"activeJobPods":    summarizeActiveJobPods(pods),
		"deployments":      summarizeDeployments(deployments),
		"services":         summarizeServices(services, endpoints),
		"ingresses":        summarizeIngresses(ingresses),
	}

	status, message := aggregateHealthStatus(namespace, components)
	return environment.EnvironmentHealth{
		Environment: environmentName,
		Status:      status,
		Message:     message,
		Components:  components,
		UpdatedAt:   now,
	}
}

func (d *HealthDiscovery) handlers(set func(interface{}), del func(interface{})) cache.ResourceEventHandlerFuncs {
	return cache.ResourceEventHandlerFuncs{
		AddFunc: set,
		UpdateFunc: func(_, newObj interface{}) {
			set(newObj)
		},
		DeleteFunc: del,
	}
}

func (d *HealthDiscovery) setNamespace(obj interface{}) {
	ns, ok := convertNamespace(obj)
	if !ok || ns == nil || !d.isManaged(ns.Name) {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.namespaces[ns.Name] = ns.DeepCopy()
}

func (d *HealthDiscovery) deleteNamespace(obj interface{}) {
	ns, ok := convertNamespace(obj)
	if !ok || ns == nil {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.namespaces, ns.Name)
	delete(d.pods, ns.Name)
	delete(d.deployments, ns.Name)
	delete(d.services, ns.Name)
	delete(d.endpoints, ns.Name)
	delete(d.ingresses, ns.Name)
}

func (d *HealthDiscovery) setPod(obj interface{}) {
	pod, ok := convertPod(obj)
	if !ok || pod == nil || !d.isManaged(pod.Namespace) {
		return
	}
	setNamespaced(d, d.pods, pod.Namespace, pod.Name, pod.DeepCopy())
}

func (d *HealthDiscovery) deletePod(obj interface{}) {
	pod, ok := convertPod(obj)
	if ok && pod != nil {
		deleteNamespaced(d, d.pods, pod.Namespace, pod.Name)
	}
}

func (d *HealthDiscovery) setDeployment(obj interface{}) {
	deployment, ok := convertDeployment(obj)
	if !ok || deployment == nil || !d.isManaged(deployment.Namespace) {
		return
	}
	setNamespaced(d, d.deployments, deployment.Namespace, deployment.Name, deployment.DeepCopy())
}

func (d *HealthDiscovery) deleteDeployment(obj interface{}) {
	deployment, ok := convertDeployment(obj)
	if ok && deployment != nil {
		deleteNamespaced(d, d.deployments, deployment.Namespace, deployment.Name)
	}
}

func (d *HealthDiscovery) setService(obj interface{}) {
	service, ok := convertService(obj)
	if !ok || service == nil || !d.isManaged(service.Namespace) {
		return
	}
	setNamespaced(d, d.services, service.Namespace, service.Name, service.DeepCopy())
}

func (d *HealthDiscovery) deleteService(obj interface{}) {
	service, ok := convertService(obj)
	if ok && service != nil {
		deleteNamespaced(d, d.services, service.Namespace, service.Name)
	}
}

func (d *HealthDiscovery) setEndpoint(obj interface{}) {
	endpoint, ok := convertEndpoint(obj)
	if !ok || endpoint == nil || !d.isManaged(endpoint.Namespace) {
		return
	}
	setNamespaced(d, d.endpoints, endpoint.Namespace, endpoint.Name, endpoint.DeepCopy())
}

func (d *HealthDiscovery) deleteEndpoint(obj interface{}) {
	endpoint, ok := convertEndpoint(obj)
	if ok && endpoint != nil {
		deleteNamespaced(d, d.endpoints, endpoint.Namespace, endpoint.Name)
	}
}

func (d *HealthDiscovery) setIngress(obj interface{}) {
	ingress, ok := convertIngress(obj)
	if !ok || ingress == nil || !d.isManaged(ingress.Namespace) {
		return
	}
	setNamespaced(d, d.ingresses, ingress.Namespace, ingress.Name, ingress.DeepCopy())
}

func (d *HealthDiscovery) deleteIngress(obj interface{}) {
	ingress, ok := convertIngress(obj)
	if ok && ingress != nil {
		deleteNamespaced(d, d.ingresses, ingress.Namespace, ingress.Name)
	}
}

func (d *HealthDiscovery) isManaged(namespace string) bool {
	if namespace == "" {
		return false
	}
	if d.environmentLookup == nil {
		return true
	}
	return d.environmentLookup(namespace)
}

func setNamespaced[T any](d *HealthDiscovery, store map[string]map[string]T, namespace, name string, value T) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if _, ok := store[namespace]; !ok {
		store[namespace] = map[string]T{}
	}
	store[namespace][name] = value
}

func deleteNamespaced[T any](d *HealthDiscovery, store map[string]map[string]T, namespace, name string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	items, ok := store[namespace]
	if !ok {
		return
	}
	delete(items, name)
	if len(items) == 0 {
		delete(store, namespace)
	}
}

func summarizePods(pods map[string]*corev1.Pod) environment.HealthComponent {
	component := environment.HealthComponent{}
	for _, pod := range sortedPodValues(pods) {
		if isJobPod(pod) {
			continue
		}
		component.Total++
		if isPodReady(pod) {
			component.Ready++
			continue
		}
		component.Warnings = append(component.Warnings, podWarning(pod))
	}
	return component
}

func summarizeJobPods(pods map[string]*corev1.Pod, phase corev1.PodPhase) environment.HealthComponent {
	component := environment.HealthComponent{}
	for _, pod := range sortedPodValues(pods) {
		if !isJobPod(pod) || pod.Status.Phase != phase {
			continue
		}
		component.Total++
		if phase == corev1.PodSucceeded {
			component.Ready++
			continue
		}
		component.Warnings = append(component.Warnings, podWarning(pod))
	}
	return component
}

func summarizeActiveJobPods(pods map[string]*corev1.Pod) environment.HealthComponent {
	component := environment.HealthComponent{}
	for _, pod := range sortedPodValues(pods) {
		if !isJobPod(pod) || pod.Status.Phase == corev1.PodSucceeded || pod.Status.Phase == corev1.PodFailed {
			continue
		}
		component.Total++
		if pod.Status.Phase == corev1.PodRunning && isPodReady(pod) {
			component.Ready++
		}
	}
	return component
}

func summarizeDeployments(deployments map[string]*appsv1.Deployment) environment.HealthComponent {
	component := environment.HealthComponent{Total: len(deployments)}
	for _, deployment := range sortedDeploymentValues(deployments) {
		desired := int32(1)
		if deployment.Spec.Replicas != nil {
			desired = *deployment.Spec.Replicas
		}
		if desired == 0 || deployment.Status.AvailableReplicas >= desired {
			component.Ready++
			continue
		}
		component.Warnings = append(component.Warnings, fmt.Sprintf("%s available %d/%d", deployment.Name, deployment.Status.AvailableReplicas, desired))
	}
	return component
}

func summarizeServices(services map[string]*corev1.Service, endpoints map[string]*corev1.Endpoints) environment.HealthComponent {
	component := environment.HealthComponent{Total: len(services)}
	for _, service := range sortedServiceValues(services) {
		if service.Spec.Type == corev1.ServiceTypeExternalName || service.Spec.ClusterIP == corev1.ClusterIPNone {
			component.Ready++
			continue
		}
		endpoint := endpoints[service.Name]
		if endpointHasReadyAddress(endpoint) {
			component.Ready++
			continue
		}
		component.Warnings = append(component.Warnings, fmt.Sprintf("%s has no ready endpoints", service.Name))
	}
	return component
}

func summarizeIngresses(ingresses map[string]*networkingv1.Ingress) environment.HealthComponent {
	component := environment.HealthComponent{Total: len(ingresses)}
	for _, ingress := range sortedIngressValues(ingresses) {
		if len(ingress.Status.LoadBalancer.Ingress) > 0 {
			component.Ready++
			continue
		}
		// Only ALB-managed ingresses publish a load balancer address back to the
		// Ingress status. Controllers such as Traefik route traffic without
		// writing Status.LoadBalancer, so an empty status is expected for them and
		// must not be treated as a degradation signal.
		if !ingressExpectsLoadBalancerStatus(ingress) {
			component.Ready++
			continue
		}
		component.Warnings = append(component.Warnings, fmt.Sprintf("%s has no load balancer address", ingress.Name))
	}
	return component
}

// ingressExpectsLoadBalancerStatus reports whether the ingress is managed by a
// controller that writes a load balancer address into Status.LoadBalancer
// (currently only the AWS Load Balancer Controller / ALB). The explicit
// IngressClassName is authoritative when set; otherwise the legacy class
// annotation and ALB-specific annotations are used as a fallback.
func ingressExpectsLoadBalancerStatus(ingress *networkingv1.Ingress) bool {
	if ingress == nil {
		return false
	}
	if ingress.Spec.IngressClassName != nil && strings.TrimSpace(*ingress.Spec.IngressClassName) != "" {
		return strings.EqualFold(strings.TrimSpace(*ingress.Spec.IngressClassName), "alb")
	}
	if value, ok := ingress.Annotations["kubernetes.io/ingress.class"]; ok && strings.TrimSpace(value) != "" {
		return strings.EqualFold(strings.TrimSpace(value), "alb")
	}
	for key := range ingress.Annotations {
		if strings.HasPrefix(key, "alb.ingress.kubernetes.io/") {
			return true
		}
	}
	return false
}

func aggregateHealthStatus(namespace *corev1.Namespace, components map[string]environment.HealthComponent) (environment.HealthStatus, string) {
	if namespace != nil && ((namespace.DeletionTimestamp != nil && !namespace.DeletionTimestamp.IsZero()) || namespace.Status.Phase == corev1.NamespaceTerminating) {
		return environment.HealthStatusTerminating, "namespace is terminating"
	}

	failed := false
	degraded := false
	warnings := make([]string, 0)
	for name, component := range components {
		if len(component.Warnings) == 0 {
			continue
		}
		warnings = append(warnings, component.Warnings...)
		if name == "pods" && hasFailedPodWarning(component.Warnings) {
			failed = true
		}
		if name == "deployments" && component.Ready == 0 && component.Total > 0 {
			failed = true
		}
		degraded = true
	}

	if failed {
		return environment.HealthStatusFailed, firstMessage(warnings, "environment has failed workloads")
	}
	if degraded {
		return environment.HealthStatusDegraded, firstMessage(warnings, "environment is degraded")
	}
	return environment.HealthStatusHealthy, "environment is healthy"
}

func hasFailedPodWarning(warnings []string) bool {
	for _, warning := range warnings {
		lower := strings.ToLower(warning)
		if strings.Contains(lower, "failed") ||
			strings.Contains(lower, "crashloopbackoff") ||
			strings.Contains(lower, "imagepullbackoff") ||
			strings.Contains(lower, "errimagepull") ||
			strings.Contains(lower, "createcontainerconfigerror") {
			return true
		}
	}
	return false
}

func firstMessage(warnings []string, fallback string) string {
	if len(warnings) == 0 {
		return fallback
	}
	return warnings[0]
}

func isPodReady(pod *corev1.Pod) bool {
	if pod == nil {
		return false
	}
	if pod.DeletionTimestamp != nil {
		return false
	}
	if pod.Status.Phase == corev1.PodSucceeded {
		return true
	}
	if pod.Status.Phase != corev1.PodRunning {
		return false
	}
	if len(pod.Status.ContainerStatuses) == 0 {
		return false
	}
	for _, status := range pod.Status.InitContainerStatuses {
		if status.State.Terminated != nil && status.State.Terminated.ExitCode == 0 {
			continue
		}
		if !status.Ready {
			return false
		}
	}
	for _, status := range pod.Status.ContainerStatuses {
		if !status.Ready {
			return false
		}
	}
	for _, condition := range pod.Status.Conditions {
		if condition.Type == corev1.PodReady {
			return condition.Status == corev1.ConditionTrue
		}
	}
	return true
}

func isJobPod(pod *corev1.Pod) bool {
	if pod == nil {
		return false
	}
	for _, owner := range pod.OwnerReferences {
		if owner.Kind == "Job" {
			return true
		}
	}
	if pod.Labels == nil {
		return false
	}
	if pod.Labels["job-name"] != "" || pod.Labels["batch.kubernetes.io/job-name"] != "" {
		return true
	}
	return false
}

func podWarning(pod *corev1.Pod) string {
	if pod == nil {
		return "unknown pod is not ready"
	}
	for _, status := range append(pod.Status.InitContainerStatuses, pod.Status.ContainerStatuses...) {
		if status.State.Waiting != nil && status.State.Waiting.Reason != "" {
			return fmt.Sprintf("%s container %s waiting: %s", pod.Name, status.Name, status.State.Waiting.Reason)
		}
		if status.State.Terminated != nil && status.State.Terminated.ExitCode != 0 {
			return fmt.Sprintf("%s container %s terminated: %s", pod.Name, status.Name, status.State.Terminated.Reason)
		}
	}
	if pod.Status.Phase == corev1.PodFailed {
		return fmt.Sprintf("%s failed", pod.Name)
	}
	return fmt.Sprintf("%s is %s", pod.Name, pod.Status.Phase)
}

func endpointHasReadyAddress(endpoint *corev1.Endpoints) bool {
	if endpoint == nil {
		return false
	}
	for _, subset := range endpoint.Subsets {
		if len(subset.Addresses) > 0 {
			return true
		}
	}
	return false
}

func sortedPodValues(items map[string]*corev1.Pod) []*corev1.Pod {
	out := make([]*corev1.Pod, 0, len(items))
	for _, item := range items {
		out = append(out, item)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func sortedDeploymentValues(items map[string]*appsv1.Deployment) []*appsv1.Deployment {
	out := make([]*appsv1.Deployment, 0, len(items))
	for _, item := range items {
		out = append(out, item)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func sortedServiceValues(items map[string]*corev1.Service) []*corev1.Service {
	out := make([]*corev1.Service, 0, len(items))
	for _, item := range items {
		out = append(out, item)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func sortedIngressValues(items map[string]*networkingv1.Ingress) []*networkingv1.Ingress {
	out := make([]*networkingv1.Ingress, 0, len(items))
	for _, item := range items {
		out = append(out, item)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func cloneNamespace(namespace *corev1.Namespace) *corev1.Namespace {
	if namespace == nil {
		return nil
	}
	return namespace.DeepCopy()
}

func clonePodMap(items map[string]*corev1.Pod) map[string]*corev1.Pod {
	out := make(map[string]*corev1.Pod, len(items))
	for key, item := range items {
		out[key] = item.DeepCopy()
	}
	return out
}

func cloneDeploymentMap(items map[string]*appsv1.Deployment) map[string]*appsv1.Deployment {
	out := make(map[string]*appsv1.Deployment, len(items))
	for key, item := range items {
		out[key] = item.DeepCopy()
	}
	return out
}

func cloneServiceMap(items map[string]*corev1.Service) map[string]*corev1.Service {
	out := make(map[string]*corev1.Service, len(items))
	for key, item := range items {
		out[key] = item.DeepCopy()
	}
	return out
}

func cloneEndpointMap(items map[string]*corev1.Endpoints) map[string]*corev1.Endpoints {
	out := make(map[string]*corev1.Endpoints, len(items))
	for key, item := range items {
		out[key] = item.DeepCopy()
	}
	return out
}

func cloneIngressMap(items map[string]*networkingv1.Ingress) map[string]*networkingv1.Ingress {
	out := make(map[string]*networkingv1.Ingress, len(items))
	for key, item := range items {
		out[key] = item.DeepCopy()
	}
	return out
}

func convertPod(obj interface{}) (*corev1.Pod, bool) {
	switch item := obj.(type) {
	case *corev1.Pod:
		return item, true
	case cache.DeletedFinalStateUnknown:
		if pod, ok := item.Obj.(*corev1.Pod); ok {
			return pod, true
		}
	}
	return nil, false
}

func convertDeployment(obj interface{}) (*appsv1.Deployment, bool) {
	switch item := obj.(type) {
	case *appsv1.Deployment:
		return item, true
	case cache.DeletedFinalStateUnknown:
		if deployment, ok := item.Obj.(*appsv1.Deployment); ok {
			return deployment, true
		}
	}
	return nil, false
}

func convertEndpoint(obj interface{}) (*corev1.Endpoints, bool) {
	switch item := obj.(type) {
	case *corev1.Endpoints:
		return item, true
	case cache.DeletedFinalStateUnknown:
		if endpoint, ok := item.Obj.(*corev1.Endpoints); ok {
			return endpoint, true
		}
	}
	return nil, false
}

func convertIngress(obj interface{}) (*networkingv1.Ingress, bool) {
	switch item := obj.(type) {
	case *networkingv1.Ingress:
		return item, true
	case cache.DeletedFinalStateUnknown:
		if ingress, ok := item.Obj.(*networkingv1.Ingress); ok {
			return ingress, true
		}
	}
	return nil, false
}
