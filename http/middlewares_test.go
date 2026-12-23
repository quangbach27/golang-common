package http

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/require"

	common "github.com/quangbach27/golang-common"
	"github.com/quangbach27/golang-common/http/auth"
)

func TestRequestLog_StatusMatchesResponse(t *testing.T) {
	tests := []struct {
		name string
		// handler is registered on GET /test. When nil, the request goes to an unknown route.
		handler    echo.HandlerFunc
		method     string
		wantStatus int
		// wantError is part of the logged error. Empty means no error is logged.
		wantError string
	}{
		{
			name:       "success",
			handler:    func(c *echo.Context) error { return c.NoContent(http.StatusOK) },
			wantStatus: http.StatusOK,
		},
		{
			name: "common error",
			handler: func(c *echo.Context) error {
				return common.NewNotFoundError("item-not-found", "item not found")
			},
			wantStatus: http.StatusNotFound,
			wantError:  "item-not-found",
		},
		{
			name:       "plain error",
			handler:    func(c *echo.Context) error { return errors.New("boom") },
			wantStatus: http.StatusInternalServerError,
			wantError:  "boom",
		},
		{
			name:       "panic",
			handler:    func(c *echo.Context) error { panic("boom") },
			wantStatus: http.StatusInternalServerError,
			wantError:  "boom",
		},
		{
			name:       "deadline exceeded",
			handler:    func(c *echo.Context) error { return context.DeadlineExceeded },
			wantStatus: http.StatusServiceUnavailable,
			wantError:  context.DeadlineExceeded.Error(),
		},
		{
			name:       "unknown route",
			wantStatus: http.StatusNotFound,
			wantError:  "Not Found",
		},
		{
			name:       "method not allowed",
			handler:    func(c *echo.Context) error { return c.NoContent(http.StatusOK) },
			method:     http.MethodPost,
			wantStatus: http.StatusMethodNotAllowed,
			wantError:  "Method Not Allowed",
		},
		{
			name: "error after partial write",
			handler: func(c *echo.Context) error {
				_, _ = c.Response().Write([]byte("partial"))
				return errors.New("boom")
			},
			wantStatus: http.StatusOK,
			wantError:  "boom",
		},
		{
			name: "panic after partial write",
			handler: func(c *echo.Context) error {
				_, _ = c.Response().Write([]byte("partial"))
				panic("boom")
			},
			wantStatus: http.StatusOK,
			wantError:  "boom",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var logs bytes.Buffer
			previous := slog.Default()
			slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
			t.Cleanup(func() { slog.SetDefault(previous) })

			verifier := auth.NewStubTokenVerifier().Add("my-token", &auth.Session{Subject: "user-123"})
			server, err := NewEchoServerWithTokenVerifier(verifier)
			require.NoError(t, err)
			if tt.handler != nil {
				server.Router().GET("/test", tt.handler)
			}

			method := tt.method
			if method == "" {
				method = http.MethodGet
			}
			req := httptest.NewRequest(method, "/test", nil)
			req.Header.Set(echo.HeaderAuthorization, "Bearer my-token")
			req.Header.Set(CorrelationIDHttpHeader, "test-correlation-id")
			rec := httptest.NewRecorder()
			server.router.ServeHTTP(rec, req)

			require.Equal(t, tt.wantStatus, rec.Code)

			var requestLogs, errorLogs []map[string]any
			for line := range strings.Lines(logs.String()) {
				var entry map[string]any
				require.NoError(t, json.Unmarshal([]byte(line), &entry))
				if entry["msg"] == "Request done" {
					requestLogs = append(requestLogs, entry)
				}
				if _, ok := entry["error"]; ok {
					errorLogs = append(errorLogs, entry)
				}
			}

			require.Len(t, requestLogs, 1)
			require.EqualValues(t, tt.wantStatus, requestLogs[0]["status"])
			require.Equal(t, "test-correlation-id", requestLogs[0]["correlation_id"])

			if tt.wantError == "" {
				require.Empty(t, errorLogs)
				return
			}
			require.Len(t, errorLogs, 1)
			require.Contains(t, errorLogs[0]["error"], tt.wantError)
			require.Equal(t, "test-correlation-id", errorLogs[0]["correlation_id"])
		})
	}
}
