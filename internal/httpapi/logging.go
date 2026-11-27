package httpapi

import (
	"log/slog"
	"net/http"
	"time"
)

type ResponseWriteWrapper struct {
	http.ResponseWriter
	statusCode int
}

func (w *ResponseWriteWrapper) WriteHeader(code int) {
	if w.statusCode != 0 {
		return
	}
	if code >= 200 {
		w.statusCode = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *ResponseWriteWrapper) Write(data []byte) (int, error) {
	if w.statusCode == 0 {
		w.statusCode = http.StatusOK
	}
	return w.ResponseWriter.Write(data)
}

func AccessLog(logger *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		wrapped := &ResponseWriteWrapper{ResponseWriter: w}
		start := time.Now()
		next.ServeHTTP(wrapped, r)

		status := wrapped.statusCode
		if status == 0 {
			status = http.StatusOK
		}
		level := slog.LevelDebug
		if status >= http.StatusBadRequest {
			level = slog.LevelInfo
		}
		logger.LogAttrs(r.Context(), level, "HTTP request",
			slog.String("method", r.Method),
			slog.String("route", r.Pattern),
			slog.Int("status", status),
			slog.Duration("duration", time.Since(start)),
		)
	})
}
