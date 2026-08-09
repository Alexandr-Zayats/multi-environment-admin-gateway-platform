package auth

import "strings"

// ProviderInfo holds the raw and display name of an OAuth/OIDC provider.
type ProviderInfo struct {
	Name    string `json:"name"`
	Display string `json:"display"`
}

// DetectProvider maps a raw provider name (as stored in the session) to a
// human-readable display name. Unknown providers fall back to title-cased
// input or "SSO" when empty.
func DetectProvider(name string) ProviderInfo {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "google":
		return ProviderInfo{Name: "google", Display: "Google"}
	case "gitlab":
		return ProviderInfo{Name: "gitlab", Display: "GitLab"}
	case "github":
		return ProviderInfo{Name: "github", Display: "GitHub"}
	case "microsoft", "azure", "azuread":
		return ProviderInfo{Name: "microsoft", Display: "Microsoft"}
	case "okta":
		return ProviderInfo{Name: "okta", Display: "Okta"}
	default:
		if name == "" {
			return ProviderInfo{Name: "sso", Display: "SSO"}
		}
		return ProviderInfo{Name: name, Display: name}
	}
}
