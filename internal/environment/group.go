package environment

import (
	"regexp"
	"strings"
)

// GroupingConfig controls namespace-to-environment grouping behaviour.
type GroupingConfig struct {
	Enabled   bool           `mapstructure:"enabled"`
	Separator string         `mapstructure:"separator"`
	Groups    []GroupPattern `mapstructure:"groups"`
}

// GroupPattern is an explicit namespace→group mapping via a regex.
type GroupPattern struct {
	Name    string `mapstructure:"name"`
	Pattern string `mapstructure:"pattern"`
}

// EnvironmentGroup aggregates one or more namespaces under a logical name.
type EnvironmentGroup struct {
	Name         string        `json:"name"`
	Namespaces   []string      `json:"namespaces"`
	Environments []Environment `json:"environments"`
}

type compiledPattern struct {
	name    string
	pattern *regexp.Regexp
}

// Grouper maps individual namespaces to logical environment groups.
type Grouper struct {
	separator string
	autoGroup bool
	patterns  []compiledPattern
}

// NewGrouper builds a Grouper from config. Returns nil when grouping is disabled.
func NewGrouper(cfg GroupingConfig) *Grouper {
	if !cfg.Enabled {
		return nil
	}
	sep := cfg.Separator
	if sep == "" {
		sep = "-"
	}
	g := &Grouper{
		separator: sep,
		autoGroup: len(cfg.Groups) == 0,
	}
	for _, gc := range cfg.Groups {
		if gc.Pattern == "" || gc.Name == "" {
			continue
		}
		re, err := regexp.Compile(gc.Pattern)
		if err != nil {
			continue
		}
		g.patterns = append(g.patterns, compiledPattern{name: gc.Name, pattern: re})
	}
	return g
}

// GroupEnvironments returns environments collected into groups, preserving input order.
func (g *Grouper) GroupEnvironments(envs []Environment) []EnvironmentGroup {
	if g == nil {
		return nil
	}
	byName := make(map[string]*EnvironmentGroup)
	var order []string

	var nsAssignment map[string]string
	if g.autoGroup && g.separator != "" {
		names := make([]string, len(envs))
		for i, env := range envs {
			names[i] = env.Name
		}
		nsAssignment = g.resolveGroups(names)
	}

	for i := range envs {
		env := envs[i]
		var groupName string
		if nsAssignment != nil {
			groupName = nsAssignment[env.Name]
		} else {
			groupName = g.resolveGroup(env.Name)
		}
		if _, ok := byName[groupName]; !ok {
			byName[groupName] = &EnvironmentGroup{Name: groupName}
			order = append(order, groupName)
		}
		grp := byName[groupName]
		grp.Namespaces = append(grp.Namespaces, env.Name)
		grp.Environments = append(grp.Environments, env)
	}

	result := make([]EnvironmentGroup, 0, len(order))
	for _, name := range order {
		result = append(result, *byName[name])
	}
	return result
}

// resolveGroups is a two-pass longest-common-prefix algorithm used when autoGroup is true.
//
// Pass 1 counts how many namespaces share each separator-aligned prefix.
// Pass 2 assigns each namespace its longest prefix whose count is ≥ 2.
// Singletons (groups that end up with exactly one member) fall back to the full namespace name.
func (g *Grouper) resolveGroups(namespaces []string) map[string]string {
	sep := g.separator

	// Pass 1: build prefix frequency table.
	prefixCount := make(map[string]int)
	for _, ns := range namespaces {
		parts := strings.Split(ns, sep)
		for i := 1; i < len(parts); i++ {
			prefixCount[strings.Join(parts[:i], sep)]++
		}
	}

	// Pass 2: assign each namespace to its longest qualifying prefix.
	assignment := make(map[string]string, len(namespaces))
	for _, ns := range namespaces {
		parts := strings.Split(ns, sep)
		group := ns
		for i := len(parts) - 1; i >= 1; i-- {
			if prefixCount[strings.Join(parts[:i], sep)] >= 2 {
				group = strings.Join(parts[:i], sep)
				break
			}
		}
		assignment[ns] = group
	}

	// Singleton rule: a prefix group with only one member reverts to the full namespace.
	memberCount := make(map[string]int, len(namespaces))
	for _, g := range assignment {
		memberCount[g]++
	}
	for ns, g := range assignment {
		if memberCount[g] == 1 {
			assignment[ns] = ns
		}
	}

	return assignment
}

func (g *Grouper) resolveGroup(ns string) string {
	for _, p := range g.patterns {
		if p.pattern.MatchString(ns) {
			return p.name
		}
	}
	if g.autoGroup && g.separator != "" {
		if idx := strings.Index(ns, g.separator); idx > 0 {
			return ns[:idx]
		}
	}
	return ns
}
