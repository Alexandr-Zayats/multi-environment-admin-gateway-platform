package audit

import (
	"context"
	"testing"
	"time"
)

type memorySink struct {
	events []Event
}

func (s *memorySink) Name() string { return "memory" }

func (s *memorySink) Write(_ context.Context, event Event) error {
	s.events = append(s.events, event)
	return nil
}

func (s *memorySink) Close(context.Context) error { return nil }

func TestPipelineNormalizesAndDeliversEvent(t *testing.T) {
	sink := &memorySink{}
	pipeline := NewPipeline(nil, Config{Enabled: true, BufferSize: 1}, sink)
	pipeline.Emit(context.Background(), Event{
		Type:      EventRBACDenial,
		Outcome:   OutcomeDenied,
		UserEmail: "User@Example.COM",
		Tool:      "MySQL",
		Action:    "Launch",
	})

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := pipeline.Close(ctx); err != nil {
		t.Fatal(err)
	}
	if len(sink.events) != 1 {
		t.Fatalf("expected one audit event, got %d", len(sink.events))
	}
	got := sink.events[0]
	if got.ID == "" || got.Timestamp.IsZero() {
		t.Fatalf("expected immutable metadata: %#v", got)
	}
	if got.UserEmail != "user@example.com" || got.Tool != "mysql" || got.Action != "launch" {
		t.Fatalf("event was not normalized: %#v", got)
	}
}
