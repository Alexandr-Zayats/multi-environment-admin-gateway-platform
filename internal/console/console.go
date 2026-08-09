package console

import (
	"context"
	"net/http"
)

// Handler is the common interface for console handlers.
type Handler interface {
	Launch(w http.ResponseWriter, r *http.Request, environmentName string)
	Proxy(w http.ResponseWriter, r *http.Request, environmentName string)
	Start(ctx context.Context)
}
