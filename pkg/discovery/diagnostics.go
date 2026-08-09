package discovery

import "time"

type InformerDiagnostics struct {
	Synced                    bool      `json:"synced"`
	Status                    string    `json:"status"`
	LastSyncAt                time.Time `json:"lastSyncAt,omitempty"`
	SyncDuration              string    `json:"syncDuration,omitempty"`
	LastEventAt               time.Time `json:"lastEventAt,omitempty"`
	LastEventAgeSeconds       float64   `json:"lastEventAgeSeconds,omitempty"`
	StaleThresholdSeconds     float64   `json:"staleThresholdSeconds,omitempty"`
	WatchdogEnabled           bool      `json:"watchdogEnabled"`
	WatchdogStaleAfter        string    `json:"watchdogStaleAfter,omitempty"`
	WatchdogRestartCount      int       `json:"watchdogRestartCount"`
	WatchdogLastRestartAt     time.Time `json:"watchdogLastRestartAt,omitempty"`
	WatchdogLastRestartReason string    `json:"watchdogLastRestartReason,omitempty"`
}

type ServiceDiagnostics struct {
	InformerDiagnostics
	WatchedNamespaces               int            `json:"watchedNamespaces"`
	EnvironmentNamespaces           int            `json:"environmentNamespaces"`
	RawWatchedServices              int            `json:"rawWatchedServices"`
	ServicesInEnvironmentNamespaces int            `json:"servicesInEnvironmentNamespaces"`
	IgnoredHeadlessServices         int            `json:"ignoredHeadlessServices"`
	IgnoredNonEnvironmentServices   int            `json:"ignoredNonEnvironmentServices"`
	ClassifiedServices              int            `json:"classifiedServices"`
	ClassifiedServiceKinds          map[string]int `json:"classifiedServiceKinds"`
	AdminUICandidates               int            `json:"adminUiCandidates"`
	// TotalClassifierWarnings is the count of ALL warnings seen in the last
	// reconciliation cycle. LastClassifierWarnings contains only the most
	// recent 10 for display; use TotalClassifierWarnings to show "X of N".
	TotalClassifierWarnings int      `json:"totalClassifierWarnings"`
	LastClassifierWarnings  []string `json:"lastClassifierWarnings,omitempty"`
}

func informerDiagnosticsSnapshot(
	synced bool,
	lastSyncAt time.Time,
	syncDuration time.Duration,
	lastEventAt time.Time,
	watchdog WatchdogOptions,
	watchdogRestarts int,
	watchdogRestartAt time.Time,
	watchdogReason string,
) InformerDiagnostics {
	now := time.Now().UTC()
	ageSeconds := 0.0
	if !lastEventAt.IsZero() {
		ageSeconds = now.Sub(lastEventAt).Seconds()
		if ageSeconds < 0 {
			ageSeconds = 0
		}
	}
	staleThreshold := watchdog.StaleAfter.Seconds()
	status := "unknown"
	if !lastEventAt.IsZero() {
		status = informerHealthStatus(synced, ageSeconds, staleThreshold)
	}
	return InformerDiagnostics{
		Synced:                    synced,
		Status:                    status,
		LastSyncAt:                lastSyncAt,
		SyncDuration:              syncDuration.String(),
		LastEventAt:               lastEventAt,
		LastEventAgeSeconds:       ageSeconds,
		StaleThresholdSeconds:     staleThreshold,
		WatchdogEnabled:           watchdog.Enabled,
		WatchdogStaleAfter:        watchdog.StaleAfter.String(),
		WatchdogRestartCount:      watchdogRestarts,
		WatchdogLastRestartAt:     watchdogRestartAt,
		WatchdogLastRestartReason: watchdogReason,
	}
}

func informerHealthStatus(synced bool, lastEventAgeSeconds, staleThresholdSeconds float64) string {
	if !synced {
		return "unsynced"
	}
	if staleThresholdSeconds <= 0 {
		return "unknown"
	}
	if lastEventAgeSeconds > 2*staleThresholdSeconds {
		return "expired"
	}
	if lastEventAgeSeconds > staleThresholdSeconds {
		return "stale"
	}
	return "ok"
}
