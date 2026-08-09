package inventory

import (
	"testing"

	"github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/environment"
)

func TestInventoryAdminUserSeesAllInventory(t *testing.T) {
	builder := fixtureBuilder(func(string) bool { return true }, []environment.Environment{
		env("dev-cms", "platform"),
		env("kan-1704-cms", "payments"),
	})

	if got := len(builder.Services()); got != 8 {
		t.Fatalf("expected all services, got %d", got)
	}
	if got := len(builder.AdminUIs()); got != 6 {
		t.Fatalf("expected all admin UI routes, got %d", got)
	}
	if got := len(builder.Databases()); got != 6 {
		t.Fatalf("expected all databases, got %d", got)
	}
	if got := len(builder.Queues()); got != 2 {
		t.Fatalf("expected all queues, got %d", got)
	}
	assertInventoryIncludesEnvironment(t, builder.Services(), "dev-cms")
	assertInventoryIncludesEnvironment(t, builder.Services(), "kan-1704-cms")
}

func TestInventoryRBACFilteringDoesNotHideDiscoveryCacheForAdmins(t *testing.T) {
	allEnvironments := []environment.Environment{
		env("dev-cms", "platform"),
		env("kan-1704-cms", "payments"),
	}
	servicesByEnvironment, routes := discoveryCacheFixture(allEnvironments)

	restrictedBuilder := Builder{
		Environments:          []environment.Environment{env("dev-cms", "platform")},
		ServicesByEnvironment: servicesByEnvironment,
		Routes:                routes,
		CanUseTool:            func(tool string) bool { return tool == "mysql" || tool == "rabbitmq" },
	}

	if got := len(routes); got != 2 {
		t.Fatalf("expected discovery route cache to keep both environments before filtering, got %d", got)
	}
	if got := len(routes["kan-1704-cms"]); got != 3 {
		t.Fatalf("expected kan-1704-cms routes to remain in discovery cache, got %#v", routes["kan-1704-cms"])
	}

	restrictedServices := restrictedBuilder.Services()
	assertInventoryIncludesEnvironment(t, restrictedServices, "dev-cms")
	assertInventoryExcludesEnvironment(t, restrictedServices, "kan-1704-cms")
	if adminUIs := restrictedBuilder.AdminUIs(); len(adminUIs) != 2 {
		t.Fatalf("expected restricted user to see only allowed mysql/rabbitmq routes in visible env, got %#v", adminUIs)
	}

	adminBuilder := Builder{
		Environments:          allEnvironments,
		ServicesByEnvironment: servicesByEnvironment,
		Routes:                routes,
		CanUseTool:            func(string) bool { return true },
	}

	adminServices := adminBuilder.Services()
	assertInventoryIncludesEnvironment(t, adminServices, "dev-cms")
	assertInventoryIncludesEnvironment(t, adminServices, "kan-1704-cms")
	assertAdminRoute(t, adminBuilder.AdminUIs(), "mysql", "phpmyadmin", int32(80), "http", "/proxy/mysql/dev-cms")
	assertAdminRouteForEnvironment(t, adminBuilder.AdminUIs(), "kan-1704-cms", "mongodb", "mongo-express", int32(8081), "http", "/proxy/mongodb/kan-1704-cms")
}

func TestInventoryPlatformTeamUserSeesOnlyPlatformEnvironment(t *testing.T) {
	builder := fixtureBuilder(func(string) bool { return true }, []environment.Environment{
		env("dev-cms", "platform"),
	})

	adminUIs := builder.AdminUIs()
	if got := len(adminUIs); got != 3 {
		t.Fatalf("expected platform admin UI routes, got %d", got)
	}
	for _, item := range adminUIs {
		if item.Environment != "dev-cms" {
			t.Fatalf("unexpected environment %s", item.Environment)
		}
	}

	databases := builder.Databases()
	if got := len(databases); got != 3 {
		t.Fatalf("expected platform database services, got %d", got)
	}
}

func TestInventoryNoMatchingTeamUserSeesEmptyInventory(t *testing.T) {
	builder := fixtureBuilder(func(string) bool { return true }, nil)

	if len(builder.Services()) != 0 || len(builder.AdminUIs()) != 0 || len(builder.Databases()) != 0 || len(builder.Queues()) != 0 {
		t.Fatalf("expected empty inventory for user with no accessible environments")
	}
}

func TestInventoryForbiddenToolsAreExcluded(t *testing.T) {
	builder := fixtureBuilder(func(tool string) bool {
		return tool == "mysql"
	}, []environment.Environment{env("dev-cms", "platform")})

	adminUIs := builder.AdminUIs()
	if got := len(adminUIs); got != 1 {
		t.Fatalf("expected one allowed admin UI route, got %d", got)
	}
	if adminUIs[0].Tool != "mysql" || adminUIs[0].ServiceName != "phpmyadmin" {
		t.Fatalf("unexpected admin UI item: %#v", adminUIs[0])
	}

	databases := builder.Databases()
	if got := len(databases); got != 1 {
		t.Fatalf("expected one allowed database item, got %d", got)
	}
	if databases[0].Kind != environment.ServiceKindMySQL {
		t.Fatalf("unexpected database item: %#v", databases[0])
	}

	if queues := builder.Queues(); len(queues) != 0 {
		t.Fatalf("expected queues to be excluded, got %#v", queues)
	}
}

func TestInventoryForbiddenToolExcludedWhileEnvironmentRemainsVisible(t *testing.T) {
	builder := fixtureBuilder(func(tool string) bool {
		return tool != "mongodb"
	}, []environment.Environment{env("dev-cms", "platform")})

	services := builder.Services()
	assertInventoryIncludesEnvironment(t, services, "dev-cms")
	for _, item := range services {
		if item.Kind == environment.ServiceKindMongoDB {
			t.Fatalf("expected mongodb service to be excluded from inventory: %#v", services)
		}
	}

	for _, item := range builder.AdminUIs() {
		if item.Tool == "mongodb" {
			t.Fatalf("expected mongodb route to be excluded from admin UI inventory: %#v", builder.AdminUIs())
		}
	}
}

func TestInventoryAdminUIRoutesAppearForAdminUser(t *testing.T) {
	builder := fixtureBuilder(func(string) bool { return true }, []environment.Environment{env("dev-cms", "platform")})

	adminUIs := builder.AdminUIs()
	assertAdminRoute(t, adminUIs, "mysql", "phpmyadmin", int32(80), "http", "/proxy/mysql/dev-cms")
	assertAdminRoute(t, adminUIs, "mongodb", "mongo-express", int32(8081), "http", "/proxy/mongodb/dev-cms")
	assertAdminRoute(t, adminUIs, "rabbitmq", "rabbitmq", int32(15672), "http", "/proxy/rabbitmq/dev-cms")
}

func TestInventoryAdminUIIncludesLaunchAccessDecision(t *testing.T) {
	builder := fixtureBuilder(func(string) bool { return true }, []environment.Environment{env("dev-cms", "platform")})
	builder.CanLaunchTool = func(env environment.Environment, tool string) bool {
		return env.Name == "dev-cms" && tool == "mysql"
	}

	adminUIs := builder.AdminUIs()
	var mysql, mongodb AdminUIItem
	for _, item := range adminUIs {
		switch item.Tool {
		case "mysql":
			mysql = item
		case "mongodb":
			mongodb = item
		}
	}

	if !mysql.LaunchAllowed {
		t.Fatalf("expected mysql launch to be allowed: %#v", mysql)
	}
	if mongodb.LaunchAllowed {
		t.Fatalf("expected mongodb launch to be disabled: %#v", mongodb)
	}
	if mongodb.ForbiddenReason == "" {
		t.Fatalf("expected disabled mongodb launch to include reason: %#v", mongodb)
	}
}

func TestDatabaseItemsIncludeAdminUIRouteMetadata(t *testing.T) {
	builder := fixtureBuilder(func(string) bool { return true }, []environment.Environment{env("dev-cms", "platform")})

	databases := builder.Databases()
	var mysql DatabaseItem
	for _, item := range databases {
		if item.Kind == environment.ServiceKindMySQL {
			mysql = item
			break
		}
	}
	if mysql.ServiceName != "mysql" {
		t.Fatalf("mysql database item not found: %#v", databases)
	}
	if !mysql.ProxyAvailable || mysql.AdminUIServiceName != "phpmyadmin" || mysql.AdminUIRoute != "/proxy/mysql/dev-cms" {
		t.Fatalf("unexpected mysql proxy metadata: %#v", mysql)
	}
}

func assertAdminRoute(t *testing.T, items []AdminUIItem, tool, service string, port int32, scheme, route string) {
	t.Helper()
	for _, item := range items {
		if item.Tool == tool {
			if item.ServiceName != service || item.Port != port || item.Scheme != scheme || item.Route != route || item.Status != "available" {
				t.Fatalf("unexpected %s route: %#v", tool, item)
			}
			return
		}
	}
	t.Fatalf("route for tool %s not found in %#v", tool, items)
}

func assertAdminRouteForEnvironment(t *testing.T, items []AdminUIItem, envName, tool, service string, port int32, scheme, route string) {
	t.Helper()
	for _, item := range items {
		if item.Environment == envName && item.Tool == tool {
			if item.ServiceName != service || item.Port != port || item.Scheme != scheme || item.Route != route || item.Status != "available" {
				t.Fatalf("unexpected %s/%s route: %#v", envName, tool, item)
			}
			return
		}
	}
	t.Fatalf("route for environment %s tool %s not found in %#v", envName, tool, items)
}

func assertInventoryIncludesEnvironment(t *testing.T, items []ServiceItem, envName string) {
	t.Helper()
	for _, item := range items {
		if item.Environment == envName {
			return
		}
	}
	t.Fatalf("expected inventory to include environment %s: %#v", envName, items)
}

func assertInventoryExcludesEnvironment(t *testing.T, items []ServiceItem, envName string) {
	t.Helper()
	for _, item := range items {
		if item.Environment == envName {
			t.Fatalf("expected inventory to exclude environment %s: %#v", envName, items)
		}
	}
}

func fixtureBuilder(canUse ToolAccessFunc, accessible []environment.Environment) Builder {
	servicesByEnv, routes := discoveryCacheFixture(accessible)
	return Builder{
		Environments:          accessible,
		ServicesByEnvironment: servicesByEnv,
		Routes:                routes,
		CanUseTool:            canUse,
	}
}

func discoveryCacheFixture(environments []environment.Environment) (map[string][]environment.Service, map[string]map[string][]environment.Service) {
	servicesByEnv := map[string][]environment.Service{}
	routes := map[string]map[string][]environment.Service{}
	for _, env := range environments {
		servicesByEnv[env.Name] = []environment.Service{
			service(env.Name, "mysql", environment.ServiceKindMySQL, 3306),
			service(env.Name, "backend-mongodb", environment.ServiceKindMongoDB, 27017),
			service(env.Name, "redis-master", environment.ServiceKindRedis, 6379),
			service(env.Name, "rabbitmq", environment.ServiceKindRabbitMQ, 5672),
		}
		routes[env.Name] = map[string][]environment.Service{
			"mysql":    {service(env.Name, "phpmyadmin", environment.ServiceKindMySQL, 80)},
			"mongodb":  {service(env.Name, "mongo-express", environment.ServiceKindMongoDB, 8081)},
			"rabbitmq": {service(env.Name, "rabbitmq", environment.ServiceKindRabbitMQ, 15672)},
		}
	}
	return servicesByEnv, routes
}

func env(name, team string) environment.Environment {
	return environment.Environment{
		Name:   name,
		Labels: map[string]string{environment.EnvironmentTeamLabel: team},
	}
}

func service(envName, name string, kind environment.ServiceKind, port int32) environment.Service {
	return environment.Service{
		Name:        name,
		Kind:        kind,
		Environment: envName,
		Namespace:   envName,
		ClusterIP:   "10.0.0.10",
		Ports: []environment.ServicePort{{
			Name:     "tcp",
			Protocol: "TCP",
			Port:     port,
		}},
	}
}
