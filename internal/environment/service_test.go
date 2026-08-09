package environment

import "testing"

func TestServiceKinds(t *testing.T) {
	services := []Service{
		{Name: "redis-a", Kind: ServiceKindRedis},
		{Name: "redis-b", Kind: ServiceKindRedis},
		{Name: "mysql-a", Kind: ServiceKindMySQL},
	}

	got := ServiceKinds(services)
	if len(got) != len(services) {
		t.Fatalf("expected %d kinds, got %d", len(services), len(got))
	}

	expected := []string{
		string(ServiceKindRedis),
		string(ServiceKindRedis),
		string(ServiceKindMySQL),
	}
	for i := range expected {
		if got[i] != expected[i] {
			t.Fatalf("service kind at %d = %q, expected %q", i, got[i], expected[i])
		}
	}
}
