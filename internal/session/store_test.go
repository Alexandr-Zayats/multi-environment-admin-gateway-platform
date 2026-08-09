package session

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestMemoryStoreTTLAndList(t *testing.T) {
	store := NewMemoryStore()
	ctx := context.Background()

	if err := store.Set(ctx, "mysql:one", []byte("1"), time.Minute); err != nil {
		t.Fatal(err)
	}
	if err := store.Set(ctx, "mongo:one", []byte("2"), time.Minute); err != nil {
		t.Fatal(err)
	}

	values, err := store.List(ctx, "mysql:")
	if err != nil {
		t.Fatal(err)
	}
	if len(values) != 1 || string(values["mysql:one"]) != "1" {
		t.Fatalf("unexpected list result: %#v", values)
	}

	if err := store.Set(ctx, "mysql:expired", []byte("x"), time.Millisecond); err != nil {
		t.Fatal(err)
	}
	time.Sleep(5 * time.Millisecond)
	if _, err := store.Get(ctx, "mysql:expired"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected expired key to be absent, got %v", err)
	}
}

func TestMemoryStoreTouch(t *testing.T) {
	store := NewMemoryStore()
	ctx := context.Background()

	if err := store.Set(ctx, "session", []byte("value"), time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if err := store.Touch(ctx, "session", time.Minute); err != nil {
		t.Fatal(err)
	}
	time.Sleep(5 * time.Millisecond)
	value, err := store.Get(ctx, "session")
	if err != nil {
		t.Fatal(err)
	}
	if string(value) != "value" {
		t.Fatalf("unexpected value %q", value)
	}
}
