package secretbroker

import (
	"context"
	"fmt"
	"strings"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	kubernetes "k8s.io/client-go/kubernetes"
)

const KubernetesProviderName = "kubernetes"

type KubernetesSecretGetter interface {
	Get(ctx context.Context, namespace, name string) (*corev1.Secret, error)
}

type KubernetesProvider struct {
	getter KubernetesSecretGetter
}

type kubernetesClientGetter struct {
	client kubernetes.Interface
}

func NewKubernetesProvider(client kubernetes.Interface) *KubernetesProvider {
	return &KubernetesProvider{getter: kubernetesClientGetter{client: client}}
}

func NewKubernetesProviderWithGetter(getter KubernetesSecretGetter) *KubernetesProvider {
	return &KubernetesProvider{getter: getter}
}

func (p *KubernetesProvider) Name() string {
	return KubernetesProviderName
}

func (p *KubernetesProvider) GetSecret(ctx context.Context, ref SecretRef) (Secret, error) {
	if p == nil || p.getter == nil {
		return Secret{}, fmt.Errorf("%w: kubernetes getter is not configured", ErrProviderNotFound)
	}
	namespace := strings.TrimSpace(ref.Namespace)
	name := strings.TrimSpace(ref.Name)
	if namespace == "" || name == "" {
		return Secret{}, fmt.Errorf("kubernetes secret namespace and name are required")
	}

	secret, err := p.getter.Get(ctx, namespace, name)
	if apierrors.IsNotFound(err) {
		return Secret{}, fmt.Errorf("%w: %s/%s", ErrSecretNotFound, namespace, name)
	}
	if err != nil {
		return Secret{}, err
	}
	if secret == nil {
		return Secret{}, fmt.Errorf("%w: %s/%s", ErrSecretNotFound, namespace, name)
	}

	data := make(map[string]string, len(secret.Data)+len(secret.StringData))
	for key, value := range secret.Data {
		data[key] = string(value)
	}
	for key, value := range secret.StringData {
		data[key] = value
	}

	return Secret{
		Ref:  ref,
		Data: data,
	}, nil
}

func (g kubernetesClientGetter) Get(ctx context.Context, namespace, name string) (*corev1.Secret, error) {
	if g.client == nil {
		return nil, fmt.Errorf("%w: kubernetes client is nil", ErrProviderNotFound)
	}
	return g.client.CoreV1().Secrets(namespace).Get(ctx, name, metav1.GetOptions{})
}
