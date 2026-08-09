package secretbroker

import (
	"context"
	"errors"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
)

type countingGetter struct {
	count  int
	secret *corev1.Secret
}

func (g *countingGetter) Get(context.Context, string, string) (*corev1.Secret, error) {
	g.count++
	return g.secret, nil
}

func TestBrokerCachesSecretsUntilExpiration(t *testing.T) {
	getter := &countingGetter{secret: &corev1.Secret{Data: map[string][]byte{"username": []byte("u"), "password": []byte("p")}}}
	broker := New(Options{
		Providers: []Provider{NewKubernetesProviderWithGetter(getter)},
		CacheTTL:  time.Minute,
	})
	now := time.Date(2026, 5, 27, 10, 0, 0, 0, time.UTC)
	broker.now = func() time.Time { return now }

	req := CredentialsRequest{
		Tool:        ToolMySQL,
		Environment: "dev",
		Namespace:   "dev-cms",
		Name:        "backend-database",
		UsernameKey: "username",
		PasswordKey: "password",
	}

	for i := 0; i < 2; i++ {
		credentials, err := broker.GetCredentials(context.Background(), req)
		if err != nil {
			t.Fatal(err)
		}
		if credentials.Username != "u" || credentials.Password != "p" {
			t.Fatalf("unexpected credentials: %#v", credentials)
		}
	}
	if getter.count != 1 {
		t.Fatalf("expected one provider call, got %d", getter.count)
	}

	now = now.Add(2 * time.Minute)
	if _, err := broker.GetCredentials(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	if getter.count != 2 {
		t.Fatalf("expected cache refresh after expiration, got %d calls", getter.count)
	}
}

func TestBrokerMissingKey(t *testing.T) {
	getter := &countingGetter{secret: &corev1.Secret{Data: map[string][]byte{"username": []byte("u")}}}
	broker := New(Options{Providers: []Provider{NewKubernetesProviderWithGetter(getter)}})

	_, err := broker.GetCredentials(context.Background(), CredentialsRequest{
		Tool:        ToolMongoDB,
		Namespace:   "dev-cms",
		Name:        "backend-mongodb",
		UsernameKey: "username",
		PasswordKey: "password",
	})
	if !errors.Is(err, ErrMissingKey) {
		t.Fatalf("expected ErrMissingKey, got %v", err)
	}
}

func TestBrokerCredentialsDefaultUsername(t *testing.T) {
	getter := &countingGetter{secret: &corev1.Secret{Data: map[string][]byte{"rabbitmq-password": []byte("secret")}}}
	broker := New(Options{Providers: []Provider{NewKubernetesProviderWithGetter(getter)}})

	credentials, err := broker.GetCredentials(context.Background(), CredentialsRequest{
		Tool:            ToolRabbitMQ,
		Namespace:       "dev-cms",
		Name:            "rabbitmq",
		UsernameKey:     "username",
		PasswordKey:     "rabbitmq-password",
		DefaultUsername: "user",
	})
	if err != nil {
		t.Fatal(err)
	}
	if credentials.Username != "user" || credentials.Password != "secret" {
		t.Fatalf("unexpected credentials: %#v", credentials)
	}
}

func TestBrokerCredentialsMissingUsernameWithoutDefault(t *testing.T) {
	getter := &countingGetter{secret: &corev1.Secret{Data: map[string][]byte{"rabbitmq-password": []byte("secret")}}}
	broker := New(Options{Providers: []Provider{NewKubernetesProviderWithGetter(getter)}})

	_, err := broker.GetCredentials(context.Background(), CredentialsRequest{
		Tool:        ToolRabbitMQ,
		Namespace:   "dev-cms",
		Name:        "rabbitmq",
		UsernameKey: "username",
		PasswordKey: "rabbitmq-password",
	})
	if !errors.Is(err, ErrMissingKey) {
		t.Fatalf("expected ErrMissingKey, got %v", err)
	}
}
