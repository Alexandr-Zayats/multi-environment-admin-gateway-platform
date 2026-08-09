// Package memcachedconsole provides a built-in stats viewer for Memcached.
// It connects directly over TCP to the Memcached ASCII protocol, collects stats,
// and renders them as a simple HTML page — no Kubernetes deployment required.
package memcachedconsole

import (
	"bufio"
	"context"
	"fmt"
	"html/template"
	"net"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/config"
	"github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/environment"
	logging "github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/logging"
	"go.uber.org/zap"
)

type listServicesFunc func(environment string) []environment.Service

// Handler serves live Memcached stats as an HTML page.
type Handler struct {
	cfg            config.MemcachedConsoleConfig
	listServices   listServicesFunc
	logger         *zap.Logger
	connectTimeout time.Duration
	readTimeout    time.Duration
}

// Config holds the dependencies needed to create a Handler.
type Config struct {
	ConsoleConfig config.MemcachedConsoleConfig
	ListServices  listServicesFunc
	Logger        *zap.Logger
}

func New(cfg Config) (*Handler, error) {
	connectTimeout := 3 * time.Second
	if cfg.ConsoleConfig.ConnectTimeout != "" {
		parsed, err := time.ParseDuration(cfg.ConsoleConfig.ConnectTimeout)
		if err != nil {
			return nil, fmt.Errorf("invalid memcached_console.connect_timeout: %w", err)
		}
		if parsed > 0 {
			connectTimeout = parsed
		}
	}

	readTimeout := 5 * time.Second
	if cfg.ConsoleConfig.ReadTimeout != "" {
		parsed, err := time.ParseDuration(cfg.ConsoleConfig.ReadTimeout)
		if err != nil {
			return nil, fmt.Errorf("invalid memcached_console.read_timeout: %w", err)
		}
		if parsed > 0 {
			readTimeout = parsed
		}
	}

	logger := cfg.Logger
	if logger == nil {
		logger = zap.NewNop()
	}

	return &Handler{
		cfg:            cfg.ConsoleConfig,
		listServices:   cfg.ListServices,
		logger:         logger,
		connectTimeout: connectTimeout,
		readTimeout:    readTimeout,
	}, nil
}

// StatsHandler resolves the Memcached service, fetches stats, and renders the HTML page.
func (h *Handler) StatsHandler(w http.ResponseWriter, r *http.Request, environmentName string) {
	logger := logging.FromRequest(r, h.logger)
	if !h.cfg.Enabled {
		http.Error(w, `{"error":"memcached console is disabled"}`, http.StatusServiceUnavailable)
		return
	}

	svc, err := h.resolveMemcachedService(environmentName)
	if err != nil {
		http.Error(w, `{"error":"no memcached service found for environment"}`, http.StatusNotFound)
		return
	}

	port := h.cfg.MemcachedPort
	if port <= 0 {
		port = 11211
	}
	// Prefer the port advertised on the service
	for _, p := range svc.Ports {
		if p.Protocol == "TCP" {
			port = p.Port
			break
		}
	}

	host := svc.Name + "." + svc.Namespace + ".svc.cluster.local"
	addr := net.JoinHostPort(host, strconv.Itoa(int(port)))

	stats, fetchErr := h.fetchStats(r.Context(), addr)
	if fetchErr != nil {
		logger.Warn("memcached stats fetch failed", zap.String("addr", addr), zap.Error(fetchErr))
		// Still render the page but show the error
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	renderStatsPage(w, environmentName, host, port, stats, fetchErr)
}

// ---- TCP stats fetcher --------------------------------------------------------

type statEntry struct {
	Key   string
	Value string
}

func (h *Handler) fetchStats(ctx context.Context, addr string) ([]statEntry, error) {
	dialer := &net.Dialer{Timeout: h.connectTimeout}
	conn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("connect to memcached: %w", err)
	}
	defer func() { _ = conn.Close() }()

	_ = conn.SetDeadline(time.Now().Add(h.readTimeout))

	if _, err := fmt.Fprint(conn, "stats\r\n"); err != nil {
		return nil, fmt.Errorf("send stats command: %w", err)
	}

	var entries []statEntry
	scanner := bufio.NewScanner(conn)
	for scanner.Scan() {
		line := scanner.Text()
		if line == "END" {
			break
		}
		if strings.HasPrefix(line, "STAT ") {
			parts := strings.SplitN(strings.TrimPrefix(line, "STAT "), " ", 2)
			if len(parts) == 2 {
				entries = append(entries, statEntry{Key: parts[0], Value: parts[1]})
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return entries, fmt.Errorf("read stats response: %w", err)
	}
	return entries, nil
}

// ---- HTML renderer -----------------------------------------------------------

var statsPageTemplate = template.Must(template.New("memcached_stats").Parse(`<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="UTF-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>Memcached — {{.Environment}}</title>
<style>
  * { box-sizing: border-box; }
  body { font-family: system-ui, sans-serif; background: #0f1117; color: #e2e8f0; margin: 0; padding: 0; }
  header { background: #1e2130; border-bottom: 1px solid #2d3148; padding: 16px 24px; display: flex; align-items: center; gap: 12px; }
  header h1 { margin: 0; font-size: 1.1rem; font-weight: 600; }
  header .env { background: #2d3748; border-radius: 4px; padding: 2px 8px; font-size: 0.8rem; color: #90cdf4; }
  header .addr { font-size: 0.8rem; color: #718096; margin-left: auto; }
  main { padding: 24px; max-width: 900px; }
  .error { background: #742a2a; border: 1px solid #fc8181; border-radius: 6px; padding: 12px 16px; margin-bottom: 20px; color: #fed7d7; font-size: 0.875rem; }
  table { width: 100%; border-collapse: collapse; font-size: 0.875rem; }
  th { text-align: left; padding: 8px 12px; border-bottom: 1px solid #2d3148; color: #90cdf4; font-weight: 500; background: #1a1f2e; }
  td { padding: 7px 12px; border-bottom: 1px solid #1e2130; font-family: ui-monospace, monospace; }
  tr:hover td { background: #1a1f2e; }
  .key { color: #a0aec0; }
  .val { color: #e2e8f0; }
  .refresh { display: inline-flex; align-items: center; gap: 6px; background: #3182ce; color: white; border: none; border-radius: 5px; padding: 6px 14px; font-size: 0.8rem; cursor: pointer; text-decoration: none; }
  .refresh:hover { background: #2b6cb0; }
</style>
</head>
<body>
<header>
  <h1>Memcached Stats</h1>
  <span class="env">{{.Environment}}</span>
  <span class="addr">{{.Host}}:{{.Port}}</span>
  <a class="refresh" href="">&#x21bb; Refresh</a>
</header>
<main>
{{if .Error}}<div class="error">⚠ {{.Error}}</div>{{end}}
{{if .Stats}}
<table>
  <thead><tr><th>Key</th><th>Value</th></tr></thead>
  <tbody>
  {{range .Stats}}
  <tr><td class="key">{{.Key}}</td><td class="val">{{.Value}}</td></tr>
  {{end}}
  </tbody>
</table>
{{else if not .Error}}
<p style="color:#718096">No stats returned.</p>
{{end}}
</main>
</body>
</html>`))

type statsPageData struct {
	Environment string
	Host        string
	Port        int32
	Stats       []statEntry
	Error       string
}

func renderStatsPage(w http.ResponseWriter, env, host string, port int32, stats []statEntry, err error) {
	sort.Slice(stats, func(i, j int) bool { return stats[i].Key < stats[j].Key })
	data := statsPageData{
		Environment: env,
		Host:        host,
		Port:        port,
		Stats:       stats,
	}
	if err != nil {
		data.Error = err.Error()
	}
	_ = statsPageTemplate.Execute(w, data)
}

// ---- helpers ------------------------------------------------------------------

func (h *Handler) resolveMemcachedService(envName string) (environment.Service, error) {
	if h.listServices == nil {
		return environment.Service{}, errNoMemcachedService
	}
	services := h.listServices(envName)
	for _, svc := range services {
		if svc.Kind == environment.ServiceKindMemcache {
			return svc, nil
		}
	}
	return environment.Service{}, errNoMemcachedService
}

var errNoMemcachedService = fmt.Errorf("no memcached service found for environment")
