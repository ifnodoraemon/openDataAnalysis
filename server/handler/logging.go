package handler

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5/middleware"
	"github.com/ifnodoraemon/openDataAnalysis/logging"
)

func RequestLoggingMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		ww := middleware.NewWrapResponseWriter(w, r.ProtoMajor)

		reqID := middleware.GetReqID(r.Context())
		if reqID != "" {
			w.Header().Set("X-Request-ID", reqID)
		}

		next.ServeHTTP(ww, r)

		if shouldSkipAccessLog(r.URL.Path) {
			return
		}

		logging.WithContext(r.Context()).Info(
			"http_request",
			slog.String("method", r.Method),
			slog.String("path", r.URL.Path),
			slog.Int("status", ww.Status()),
			slog.Int("bytes", ww.BytesWritten()),
			slog.Int64("duration_ms", time.Since(start).Milliseconds()),
			slog.String("remote", clientIP(r)),
		)
	})
}

func MaxBodySizeMiddleware(maxBytes int64) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Body != nil && r.ContentLength > maxBytes {
				http.Error(w, "请求体过大", http.StatusRequestEntityTooLarge)
				return
			}
			if r.Body != nil {
				r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
			}
			next.ServeHTTP(w, r)
		})
	}
}

func shouldSkipAccessLog(path string) bool {
	return path == "/api/health" || path == "/api/readyz"
}

func writeHandlerError(w http.ResponseWriter, status int, message string, err error) {
	if err != nil {
		logging.WithContext(context.Background()).Error(
			"handler_error",
			slog.Int("status", status),
			slog.String("message", message),
			slog.String("error", err.Error()),
		)
	}
	http.Error(w, message, status)
}

// clientIP logs the resolved client IP; proxy headers only count for trusted peers.
func clientIP(r *http.Request) string {
	return getClientIP(r)
}
