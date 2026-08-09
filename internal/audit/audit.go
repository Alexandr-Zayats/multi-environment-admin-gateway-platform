package audit

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	logging "github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/logging"
	"go.uber.org/zap"
)

type EventType string
type Outcome string

const (
	EventEnvironmentAccess EventType = "environment.access"
	EventAdminUIAccess     EventType = "admin_ui.access"
	EventProxyRequest      EventType = "proxy.request"
	EventAuthentication    EventType = "authentication"
	EventRBACDenial        EventType = "rbac.denial"
)

const (
	OutcomeSuccess Outcome = "success"
	OutcomeDenied  Outcome = "denied"
	OutcomeFailure Outcome = "failure"
)

type Event struct {
	ID            string         `json:"id"`
	Timestamp     time.Time      `json:"timestamp"`
	Type          EventType      `json:"type"`
	Outcome       Outcome        `json:"outcome"`
	UserEmail     string         `json:"userEmail,omitempty"`
	UserRole      string         `json:"userRole,omitempty"`
	Teams         []string       `json:"teams,omitempty"`
	Environment   string         `json:"environment,omitempty"`
	Tool          string         `json:"tool,omitempty"`
	Action        string         `json:"action,omitempty"`
	Method        string         `json:"method,omitempty"`
	Path          string         `json:"path,omitempty"`
	Status        int            `json:"status,omitempty"`
	RemoteAddr    string         `json:"remoteAddr,omitempty"`
	UserAgent     string         `json:"userAgent,omitempty"`
	RequestID     string         `json:"requestId,omitempty"`
	CorrelationID string         `json:"correlationId,omitempty"`
	Reason        string         `json:"reason,omitempty"`
	Metadata      map[string]any `json:"metadata,omitempty"`
}

type Sink interface {
	Name() string
	Write(ctx context.Context, event Event) error
	Close(ctx context.Context) error
}

type Emitter interface {
	Emit(ctx context.Context, event Event)
}

type Pipeline struct {
	logger *zap.Logger
	sinks  []Sink
	ch     chan Event
	wg     sync.WaitGroup
	closed chan struct{}
}

type Config struct {
	Enabled    bool
	BufferSize int
}

func NewPipeline(logger *zap.Logger, cfg Config, sinks ...Sink) *Pipeline {
	if logger == nil {
		logger = zap.NewNop()
	}
	if cfg.BufferSize <= 0 {
		cfg.BufferSize = 1024
	}
	p := &Pipeline{
		logger: logger.Named("audit"),
		sinks:  compactSinks(sinks),
		ch:     make(chan Event, cfg.BufferSize),
		closed: make(chan struct{}),
	}
	if !cfg.Enabled || len(p.sinks) == 0 {
		p.sinks = []Sink{NewLogSink(logger)}
	}
	p.wg.Add(1)
	go p.run()
	return p
}

func (p *Pipeline) Emit(ctx context.Context, event Event) {
	if p == nil {
		return
	}
	event = NormalizeEvent(ctx, event)
	select {
	case <-p.closed:
		return
	default:
	}

	select {
	case p.ch <- event:
	default:
		p.logger.Warn("audit event dropped", zap.String("event_id", event.ID), zap.String("event_type", string(event.Type)))
	}
}

func (p *Pipeline) Close(ctx context.Context) error {
	if p == nil {
		return nil
	}
	select {
	case <-p.closed:
		return nil
	default:
		close(p.closed)
		close(p.ch)
	}

	done := make(chan struct{})
	go func() {
		p.wg.Wait()
		close(done)
	}()

	select {
	case <-done:
	case <-ctx.Done():
		return ctx.Err()
	}

	var errs []error
	for _, sink := range p.sinks {
		if err := sink.Close(ctx); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (p *Pipeline) run() {
	defer p.wg.Done()
	for event := range p.ch {
		for _, sink := range p.sinks {
			if err := sink.Write(context.Background(), event); err != nil {
				p.logger.Warn("audit sink write failed",
					zap.String("sink", sink.Name()),
					zap.String("event_id", event.ID),
					zap.String("event_type", string(event.Type)),
					zap.Error(err),
				)
			}
		}
	}
}

func FromRequest(r *http.Request, event Event) Event {
	if r == nil {
		return event
	}
	event.Method = r.Method
	event.Path = r.URL.Path
	event.RemoteAddr = r.RemoteAddr
	event.UserAgent = r.UserAgent()
	event.RequestID = logging.RequestIDFromRequest(r)
	event.CorrelationID = logging.CorrelationIDFromRequest(r)
	return event
}

func NormalizeEvent(ctx context.Context, event Event) Event {
	if event.ID == "" {
		event.ID = newID()
	}
	if event.Timestamp.IsZero() {
		event.Timestamp = time.Now().UTC()
	} else {
		event.Timestamp = event.Timestamp.UTC()
	}
	event.UserEmail = strings.ToLower(strings.TrimSpace(event.UserEmail))
	event.UserRole = strings.ToLower(strings.TrimSpace(event.UserRole))
	event.Environment = strings.TrimSpace(event.Environment)
	event.Tool = strings.ToLower(strings.TrimSpace(event.Tool))
	event.Action = strings.ToLower(strings.TrimSpace(event.Action))
	if event.Outcome == "" {
		event.Outcome = OutcomeSuccess
	}
	if event.Metadata != nil {
		copied := make(map[string]any, len(event.Metadata))
		for k, v := range event.Metadata {
			copied[k] = v
		}
		event.Metadata = copied
	}
	select {
	case <-ctx.Done():
	default:
	}
	return event
}

func JSONFields(event Event) []zap.Field {
	payload, _ := json.Marshal(event)
	return []zap.Field{
		zap.String("audit_event_id", event.ID),
		zap.String("audit_event_type", string(event.Type)),
		zap.String("audit_outcome", string(event.Outcome)),
		zap.ByteString("audit_event", payload),
	}
}

func compactSinks(in []Sink) []Sink {
	out := make([]Sink, 0, len(in))
	for _, sink := range in {
		if sink != nil {
			out = append(out, sink)
		}
	}
	return out
}

func newID() string {
	var buf [18]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "audit-" + time.Now().UTC().Format("20060102150405.000000000")
	}
	return base64.RawURLEncoding.EncodeToString(buf[:])
}
