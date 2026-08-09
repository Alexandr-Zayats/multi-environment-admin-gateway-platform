package logging

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/metrics"
	"go.uber.org/zap"
)

const (
	requestIDHeader     = "X-Request-ID"
	correlationIDHeader = "X-Correlation-ID"
	reqIDBytes          = 18
)

type requestIDContextKey struct{}
type correlationIDContextKey struct{}
type loggerContextKey struct{}

type responseRecorder struct {
	http.ResponseWriter
	status int
	bytes  int64
}

func (r *responseRecorder) WriteHeader(statusCode int) {
	r.status = statusCode
	r.ResponseWriter.WriteHeader(statusCode)
}

func (r *responseRecorder) Write(data []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	n, err := r.ResponseWriter.Write(data)
	r.bytes += int64(n)
	return n, err
}

func (r *responseRecorder) Flush() {
	if flusher, ok := r.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

func Middleware(logger *zap.Logger) func(http.Handler) http.Handler {
	if logger == nil {
		logger = zap.NewNop()
	}

	baseLogger := logger.With(zap.String("component", "http"))

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requestID := strings.TrimSpace(r.Header.Get(requestIDHeader))
			if requestID == "" {
				requestID = generateID()
			}
			correlationID := strings.TrimSpace(r.Header.Get(correlationIDHeader))
			if correlationID == "" {
				correlationID = requestID
			}

			requestLogger := baseLogger.With(
				zap.String("request_id", requestID),
				zap.String("correlation_id", correlationID),
			)

			ctx := context.WithValue(r.Context(), requestIDContextKey{}, requestID)
			ctx = context.WithValue(ctx, correlationIDContextKey{}, correlationID)
			ctx = context.WithValue(ctx, loggerContextKey{}, requestLogger)
			r = r.WithContext(ctx)

			w.Header().Set(requestIDHeader, requestID)
			w.Header().Set(correlationIDHeader, correlationID)

			recorder := &responseRecorder{ResponseWriter: w, status: 0}
			startedAt := time.Now()
			status := 0

			defer func() {
				if rec := recover(); rec != nil {
					requestLogger.Error("http handler panic",
						zap.Any("panic", rec),
						zap.String("path", r.URL.Path),
						zap.String("method", r.Method),
					)
					http.Error(recorder, `{"error":"internal server error"}`, http.StatusInternalServerError)
					status = http.StatusInternalServerError
				}
				if status == 0 {
					status = recorder.status
				}
				if status == 0 {
					status = http.StatusOK
				}
				recordingDuration := time.Since(startedAt)
				metrics.RecordHTTPRequest(r.Method, r.URL.Path, status, recordingDuration)
			}()

			next.ServeHTTP(recorder, r)
			status = recorder.status

			requestLogger.Info("http request completed",
				zap.String("method", r.Method),
				zap.String("path", r.URL.Path),
				zap.String("query", r.URL.RawQuery),
				zap.String("remote_addr", r.RemoteAddr),
				zap.Int("status", status),
				zap.Int64("bytes", recorder.bytes),
				zap.String("user_agent", r.UserAgent()),
				zap.Duration("duration_ms", time.Since(startedAt)),
			)
		})
	}
}

func FromContext(ctx context.Context, fallback *zap.Logger) *zap.Logger {
	if ctx == nil {
		if fallback != nil {
			return fallback
		}
		return zap.NewNop()
	}
	if ctxLogger, ok := ctx.Value(loggerContextKey{}).(*zap.Logger); ok && ctxLogger != nil {
		return ctxLogger
	}
	if fallback != nil {
		return fallback
	}
	return zap.NewNop()
}

func FromRequest(r *http.Request, fallback *zap.Logger) *zap.Logger {
	if r == nil {
		if fallback != nil {
			return fallback
		}
		return zap.NewNop()
	}
	return FromContext(r.Context(), fallback)
}

func requestIDFromRequest(r *http.Request) string {
	if r == nil {
		return ""
	}
	if requestID, ok := r.Context().Value(requestIDContextKey{}).(string); ok {
		return requestID
	}
	return ""
}

func correlationIDFromRequest(r *http.Request) string {
	if r == nil {
		return ""
	}
	if correlationID, ok := r.Context().Value(correlationIDContextKey{}).(string); ok {
		return correlationID
	}
	return ""
}

func RequestIDFromRequest(r *http.Request) string {
	return requestIDFromRequest(r)
}

func CorrelationIDFromRequest(r *http.Request) string {
	return correlationIDFromRequest(r)
}

func generateID() string {
	buffer := make([]byte, reqIDBytes)
	if _, err := rand.Read(buffer); err != nil {
		return fmt.Sprintf("rid-%d", time.Now().UnixNano())
	}
	return base64.RawURLEncoding.EncodeToString(buffer)
}
