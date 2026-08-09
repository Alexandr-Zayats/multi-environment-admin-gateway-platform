package kubernetesclient

import (
	"context"
	"fmt"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/informers"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
)

const (
	defaultKubernetesRetryMax    = 5
	defaultKubernetesRetryDelay  = 1 * time.Second
	defaultKubernetesConnTimeout = 5 * time.Second
)

type Config struct {
	MaxRetryAttempts int
	RetryDelay       time.Duration
	ConnectTimeout   time.Duration
	MasterURL        string
	KubeconfigPath   string
}

type Client struct {
	clientset       *kubernetes.Clientset
	informerFactory informers.SharedInformerFactory
	connectTimeout  time.Duration
}

type HealthStatus struct {
	Available     bool      `json:"available"`
	ServerVersion string    `json:"serverVersion"`
	CheckDuration string    `json:"checkDuration"`
	Error         string    `json:"error,omitempty"`
	CheckedAt     time.Time `json:"checkedAt"`
}

func NewConfigWithDefaults(in Config) Config {
	if in.MaxRetryAttempts <= 0 {
		in.MaxRetryAttempts = defaultKubernetesRetryMax
	}
	if in.RetryDelay <= 0 {
		in.RetryDelay = defaultKubernetesRetryDelay
	}
	if in.ConnectTimeout <= 0 {
		in.ConnectTimeout = defaultKubernetesConnTimeout
	}
	return in
}

func New(ctx context.Context, cfg Config) (*Client, error) {
	cfg = NewConfigWithDefaults(cfg)
	clientset, err := connectWithRetry(ctx, cfg)
	if err != nil {
		return nil, err
	}

	informerFactory := informers.NewSharedInformerFactory(clientset, 0)
	if err := validateConnectivity(ctx, clientset, cfg.ConnectTimeout); err != nil {
		return nil, err
	}

	return &Client{
		clientset:       clientset,
		informerFactory: informerFactory,
		connectTimeout:  cfg.ConnectTimeout,
	}, nil
}

func (c *Client) Clientset() *kubernetes.Clientset {
	return c.clientset
}

func (c *Client) InformerFactory() informers.SharedInformerFactory {
	return c.informerFactory
}

func (c *Client) HealthCheck(ctx context.Context) HealthStatus {
	start := time.Now()
	// Discovery().ServerVersion() does not accept a context; we still derive
	// cancel so the timeout goroutine is released promptly after the call.
	_, cancel := context.WithTimeout(ctx, c.connectTimeout)
	defer cancel()

	version, err := c.clientset.Discovery().ServerVersion()
	duration := time.Since(start).String()
	status := HealthStatus{
		CheckedAt:     time.Now(),
		CheckDuration: duration,
	}

	if err != nil {
		status.Available = false
		status.Error = err.Error()
		return status
	}

	status.Available = true
	if version != nil {
		status.ServerVersion = version.GitVersion
	}
	return status
}

func connectWithRetry(ctx context.Context, cfg Config) (*kubernetes.Clientset, error) {
	var lastErr error
	for attempt := 0; attempt < cfg.MaxRetryAttempts; attempt++ {
		restCfg, err := resolveKubeConfig(cfg)
		if err == nil {
			clientset, err := kubernetes.NewForConfig(restCfg)
			if err == nil {
				return clientset, nil
			}
			lastErr = err
		} else {
			lastErr = err
		}

		if attempt == cfg.MaxRetryAttempts-1 {
			break
		}
		if !sleepWithContext(ctx, cfg.RetryDelay*(1<<attempt)) {
			return nil, ctx.Err()
		}
	}
	return nil, fmt.Errorf("kubernetes client initialization failed after %d attempts: %w", cfg.MaxRetryAttempts, lastErr)
}

func validateConnectivity(ctx context.Context, clientset *kubernetes.Clientset, timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	_, err := clientset.CoreV1().Namespaces().List(ctx, metav1.ListOptions{
		Limit: 1,
	})
	return err
}

func resolveKubeConfig(cfg Config) (*rest.Config, error) {
	if cfg.KubeconfigPath != "" {
		return clientcmd.BuildConfigFromFlags(cfg.MasterURL, cfg.KubeconfigPath)
	}
	if cfg.MasterURL != "" {
		return clientcmd.BuildConfigFromFlags(cfg.MasterURL, "")
	}

	inClusterCfg, err := rest.InClusterConfig()
	if err == nil {
		return inClusterCfg, nil
	}

	return clientcmd.NewNonInteractiveDeferredLoadingClientConfig(
		clientcmd.NewDefaultClientConfigLoadingRules(),
		&clientcmd.ConfigOverrides{},
	).ClientConfig()
}

func sleepWithContext(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}
