package audit

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"go.uber.org/zap"
)

type LogSink struct {
	logger *zap.Logger
}

type HTTPSink struct {
	name    string
	url     string
	headers map[string]string
	client  *http.Client
}

func NewLogSink(logger *zap.Logger) *LogSink {
	if logger == nil {
		logger = zap.NewNop()
	}
	return &LogSink{logger: logger.Named("audit")}
}

func (s *LogSink) Name() string {
	return "log"
}

func (s *LogSink) Write(_ context.Context, event Event) error {
	s.logger.Info("audit event", JSONFields(event)...)
	return nil
}

func (s *LogSink) Close(context.Context) error {
	return nil
}

func NewHTTPSink(name, url string, headers map[string]string, timeout time.Duration) (*HTTPSink, error) {
	name = strings.TrimSpace(name)
	url = strings.TrimSpace(url)
	if name == "" || url == "" {
		return nil, fmt.Errorf("audit http sink name and url are required")
	}
	if timeout <= 0 {
		timeout = 3 * time.Second
	}
	copiedHeaders := make(map[string]string, len(headers))
	for key, value := range headers {
		key = strings.TrimSpace(key)
		if key == "" {
			continue
		}
		copiedHeaders[key] = value
	}
	return &HTTPSink{
		name:    name,
		url:     url,
		headers: copiedHeaders,
		client:  &http.Client{Timeout: timeout},
	}, nil
}

func (s *HTTPSink) Name() string {
	return s.name
}

func (s *HTTPSink) Write(ctx context.Context, event Event) error {
	payload, err := json.Marshal(event)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.url, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	for key, value := range s.headers {
		req.Header.Set(key, value)
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("audit sink %s returned status %d", s.name, resp.StatusCode)
	}
	return nil
}

func (s *HTTPSink) Close(context.Context) error {
	if s.client != nil {
		s.client.CloseIdleConnections()
	}
	return nil
}
