package discovery

import (
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

const (
	DefaultInformerResyncPeriod = 30 * time.Second
	DefaultInformerWatchTimeout = 90 * time.Second
)

func applyInformerWatchTimeout(opts *metav1.ListOptions) {
	if opts == nil {
		return
	}
	timeoutSeconds := int64(DefaultInformerWatchTimeout / time.Second)
	opts.TimeoutSeconds = &timeoutSeconds
}
