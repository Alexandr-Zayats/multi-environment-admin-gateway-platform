package environment_test

import (
	"testing"

	"github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/environment"
)

func TestGrouper_AutoGroupBySeparator(t *testing.T) {
	g := environment.NewGrouper(environment.GroupingConfig{
		Enabled:   true,
		Separator: "-",
	})
	if g == nil {
		t.Fatal("expected non-nil Grouper when enabled")
	}

	envs := []environment.Environment{
		{Name: "dev-cms"},
		{Name: "dev-api"},
		{Name: "dev-frontend"},
		{Name: "prod-cms"}, // singleton: "prod" prefix count=1 < 2, falls back to full name
		{Name: "standalone"},
	}

	groups := g.GroupEnvironments(envs)
	if len(groups) != 3 {
		t.Fatalf("expected 3 groups, got %d: %v", len(groups), groups)
	}

	byName := make(map[string]environment.EnvironmentGroup)
	for _, grp := range groups {
		byName[grp.Name] = grp
	}

	dev, ok := byName["dev"]
	if !ok {
		t.Fatal("expected group 'dev'")
	}
	if len(dev.Namespaces) != 3 {
		t.Errorf("dev group: expected 3 namespaces, got %d", len(dev.Namespaces))
	}

	// "prod" prefix has count=1, so prod-cms stays as its own group.
	prodCMS, ok := byName["prod-cms"]
	if !ok {
		t.Fatal("expected group 'prod-cms' (singleton: prefix count < 2)")
	}
	if len(prodCMS.Namespaces) != 1 {
		t.Errorf("prod-cms group: expected 1 namespace, got %d", len(prodCMS.Namespaces))
	}

	solo, ok := byName["standalone"]
	if !ok {
		t.Fatal("expected group 'standalone' (no separator)")
	}
	if len(solo.Namespaces) != 1 {
		t.Errorf("standalone group: expected 1 namespace, got %d", len(solo.Namespaces))
	}
}

func TestGrouper_MultiSegmentLCP(t *testing.T) {
	g := environment.NewGrouper(environment.GroupingConfig{
		Enabled:   true,
		Separator: "-",
	})

	// kan-1686-cms, kan-1686-api → group "kan-1686"
	// kan-1722-cms, kan-1722-api → group "kan-1722"
	// kan-1232               → "kan" count=5 ≥ 2 but singleton after others grab sub-groups → "kan-1232"
	envs := []environment.Environment{
		{Name: "kan-1686-cms"},
		{Name: "kan-1686-api"},
		{Name: "kan-1722-cms"},
		{Name: "kan-1722-api"},
		{Name: "kan-1232"},
	}

	groups := g.GroupEnvironments(envs)
	if len(groups) != 3 {
		t.Fatalf("expected 3 groups, got %d: %v", len(groups), groups)
	}

	byName := make(map[string]environment.EnvironmentGroup)
	for _, grp := range groups {
		byName[grp.Name] = grp
	}

	if g1, ok := byName["kan-1686"]; !ok {
		t.Fatal("expected group 'kan-1686'")
	} else if len(g1.Namespaces) != 2 {
		t.Errorf("kan-1686: expected 2 namespaces, got %d", len(g1.Namespaces))
	}

	if g2, ok := byName["kan-1722"]; !ok {
		t.Fatal("expected group 'kan-1722'")
	} else if len(g2.Namespaces) != 2 {
		t.Errorf("kan-1722: expected 2 namespaces, got %d", len(g2.Namespaces))
	}

	if g3, ok := byName["kan-1232"]; !ok {
		t.Fatal("expected group 'kan-1232' (singleton after sub-group assignment)")
	} else if len(g3.Namespaces) != 1 {
		t.Errorf("kan-1232: expected 1 namespace, got %d", len(g3.Namespaces))
	}
}

func TestGrouper_ExplicitPatterns(t *testing.T) {
	g := environment.NewGrouper(environment.GroupingConfig{
		Enabled:   true,
		Separator: "-",
		Groups: []environment.GroupPattern{
			{Name: "dev", Pattern: `^dev-`},
			{Name: "stg", Pattern: `^stg-`},
		},
	})

	envs := []environment.Environment{
		{Name: "dev-cms"},
		{Name: "stg-api"},
		{Name: "unknown-ns"},
	}

	groups := g.GroupEnvironments(envs)
	byName := make(map[string]environment.EnvironmentGroup)
	for _, grp := range groups {
		byName[grp.Name] = grp
	}

	if byName["dev"].Namespaces[0] != "dev-cms" {
		t.Errorf("unexpected dev namespace: %v", byName["dev"].Namespaces)
	}
	if byName["stg"].Namespaces[0] != "stg-api" {
		t.Errorf("unexpected stg namespace: %v", byName["stg"].Namespaces)
	}
	// with explicit patterns and autoGroup=false, unknown-ns falls back to its full name
	if _, ok := byName["unknown-ns"]; !ok {
		t.Error("expected 'unknown-ns' to form its own group when no pattern matches")
	}
}

func TestGrouper_Disabled(t *testing.T) {
	g := environment.NewGrouper(environment.GroupingConfig{Enabled: false})
	if g != nil {
		t.Error("expected nil Grouper when disabled")
	}
}

func TestGrouper_NilSafe(t *testing.T) {
	var g *environment.Grouper
	result := g.GroupEnvironments([]environment.Environment{{Name: "test"}})
	if result != nil {
		t.Errorf("expected nil from nil Grouper, got %v", result)
	}
}

func TestGrouper_PreservesOrder(t *testing.T) {
	g := environment.NewGrouper(environment.GroupingConfig{Enabled: true, Separator: "-"})
	envs := []environment.Environment{
		{Name: "prod-api"},
		{Name: "dev-cms"},
		{Name: "prod-cms"},
		{Name: "dev-api"},
	}
	groups := g.GroupEnvironments(envs)
	if groups[0].Name != "prod" {
		t.Errorf("expected first group to be 'prod' (input order), got %q", groups[0].Name)
	}
	if groups[1].Name != "dev" {
		t.Errorf("expected second group to be 'dev', got %q", groups[1].Name)
	}
}
