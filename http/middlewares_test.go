package http

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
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
		// wantLevel is the level of the logged error. Defaults to the level matching wantStatus.
		wantLevel string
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
			wantLevel:  "ERROR",
		},
		{
			name: "panic after partial write",
			handler: func(c *echo.Context) error {
				_, _ = c.Response().Write([]byte("partial"))
				panic("boom")
			},
			wantStatus: http.StatusOK,
			wantError:  "boom",
			wantLevel:  "ERROR",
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

			wantLevel := tt.wantLevel
			if wantLevel == "" {
				wantLevel = "INFO"
				if tt.wantStatus >= http.StatusInternalServerError {
					wantLevel = "ERROR"
				}
			}
			require.Equal(t, wantLevel, errorLogs[0]["level"])
		})
	}
}

const testClientIPHeader = "X-Client-IP"

func newTestServer(t *testing.T, updateConfig func(c *EchoServerConfig)) *EchoServer {
	t.Helper()

	server, err := NewEchoServer(updateConfig)
	require.NoError(t, err)

	ok := func(c *echo.Context) error { return c.NoContent(http.StatusOK) }
	server.Router().GET("/healthz", ok)
	server.Router().GET("/test", ok)
	server.Router().GET("/files/*", ok)
	server.Router().POST("/bind", func(c *echo.Context) error {
		var body struct {
			Name string `json:"name"`
		}
		if err := c.Bind(&body); err != nil {
			return err
		}
		return c.String(http.StatusOK, body.Name)
	})

	return server
}

func serve(server *EchoServer, req *http.Request) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	server.router.ServeHTTP(rec, req)
	return rec
}

func TestBodyLimit(t *testing.T) {
	server := newTestServer(t, func(c *EchoServerConfig) { c.MaxBodyBytes = 20 })

	small := `{"name":"bob"}`
	large := `{"name":"` + strings.Repeat("a", 20) + `"}`

	tests := []struct {
		name    string
		body    string
		chunked bool
		want    int
	}{
		{"within limit", small, false, http.StatusOK},
		{"within limit chunked", small, true, http.StatusOK},
		{"over limit", large, false, http.StatusRequestEntityTooLarge},
		{"over limit chunked", large, true, http.StatusRequestEntityTooLarge},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var body io.Reader = strings.NewReader(tt.body)
			if tt.chunked {
				// Hides the length, so only reading the body can detect the limit.
				body = io.MultiReader(body)
			}
			req := httptest.NewRequest(http.MethodPost, "/bind", body)
			if tt.chunked {
				require.EqualValues(t, -1, req.ContentLength)
			}
			req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)

			rec := serve(server, req)

			require.Equal(t, tt.want, rec.Code)
			if tt.want == http.StatusOK {
				require.Equal(t, "bob", rec.Body.String())
			}
		})
	}
}

func TestRateLimit_ResponseIsReadableByBrowser(t *testing.T) {
	const origin = "http://localhost:3000"
	server := newTestServer(t, func(c *EchoServerConfig) {
		c.RateLimitPerSecond = 0.001
		c.RateLimitBurst = 2
	})

	var rec *httptest.ResponseRecorder
	for _, want := range []int{http.StatusOK, http.StatusOK, http.StatusTooManyRequests} {
		req := httptest.NewRequest(http.MethodGet, "/test", nil)
		req.Header.Set(echo.HeaderOrigin, origin)
		rec = serve(server, req)
		require.Equal(t, want, rec.Code)
	}

	require.Equal(t, origin, rec.Header().Get(echo.HeaderAccessControlAllowOrigin))
	require.Contains(t, rec.Header().Get(echo.HeaderAccessControlExposeHeaders), echo.HeaderRetryAfter)
	require.NotEmpty(t, rec.Header().Get(echo.HeaderRetryAfter))
	require.NotEmpty(t, rec.Header().Get(CorrelationIDHttpHeader))
}

func TestRateLimit_Key(t *testing.T) {
	const (
		peerA = "192.0.2.1:1000"
		peerB = "192.0.2.2:1000"
	)
	type client struct {
		peer    string
		headers []string
	}
	tests := []struct {
		name          string
		header        string
		first, second client
		wantShared    bool
	}{
		{"same peer, other port", "", client{peerA, nil}, client{"192.0.2.1:2000", nil}, true},
		{"different peers", "", client{peerA, nil}, client{peerB, nil}, false},
		{
			"forged header is ignored when not configured", "",
			client{peerA, []string{"203.0.113.1"}},
			client{peerA, []string{"203.0.113.2"}},
			true,
		},
		{
			"different header IPs", testClientIPHeader,
			client{peerA, []string{"203.0.113.1"}},
			client{peerA, []string{"203.0.113.2"}},
			false,
		},
		{
			"same header IP, different peers", testClientIPHeader,
			client{peerA, []string{"203.0.113.1"}},
			client{peerB, []string{"203.0.113.1"}},
			true,
		},
		{
			"same IPv6 /64", testClientIPHeader,
			client{peerA, []string{"2001:db8:0:1::1"}},
			client{peerA, []string{"2001:db8:0:1:ffff::2"}},
			true,
		},
		{
			"different IPv6 /64", testClientIPHeader,
			client{peerA, []string{"2001:db8:0:1::1"}},
			client{peerA, []string{"2001:db8:0:2::1"}},
			false,
		},
		{"IPv6 peers in the same /64", "", client{"[2001:db8::1]:1", nil}, client{"[2001:db8::2]:1", nil}, true},
		{
			"IPv4-mapped IPv6", testClientIPHeader,
			client{peerA, []string{"203.0.113.1"}},
			client{peerA, []string{"::ffff:203.0.113.1"}},
			true,
		},
		{"missing header uses peer", testClientIPHeader, client{peerA, nil}, client{peerB, nil}, false},
		{
			"invalid header uses peer", testClientIPHeader,
			client{peerA, []string{"foo"}},
			client{peerA, []string{"bar"}},
			true,
		},
		{
			"IP list uses peer", testClientIPHeader,
			client{peerA, []string{"203.0.113.1, 10.0.0.1"}},
			client{peerA, []string{"203.0.113.2, 10.0.0.1"}},
			true,
		},
		{
			"repeated header uses peer", testClientIPHeader,
			client{peerA, []string{"203.0.113.1", "10.0.0.1"}},
			client{peerA, []string{"203.0.113.2", "10.0.0.1"}},
			true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := newTestServer(t, func(c *EchoServerConfig) {
				c.RateLimitPerSecond = 0.001
				c.RateLimitBurst = 1
				c.ClientIPHeader = tt.header
			})
			send := func(from client) int {
				req := httptest.NewRequest(http.MethodGet, "/test", nil)
				req.RemoteAddr = from.peer
				for _, value := range from.headers {
					req.Header.Add(testClientIPHeader, value)
				}
				return serve(server, req).Code
			}

			want := http.StatusOK
			if tt.wantShared {
				want = http.StatusTooManyRequests
			}
			require.Equal(t, http.StatusOK, send(tt.first))
			require.Equal(t, want, send(tt.second))
		})
	}
}

func TestOriginSecret(t *testing.T) {
	server := newTestServer(t, func(c *EchoServerConfig) { c.OriginSecret = "s3cret" })

	tests := []struct {
		name, path, secret string
		want               int
	}{
		{"matching secret", "/test", "s3cret", http.StatusOK},
		{"missing secret", "/test", "", http.StatusForbidden},
		{"wrong secret", "/test", "s3creT", http.StatusForbidden},
		{"unknown route", "/unknown", "", http.StatusForbidden},
		{"healthz is exempt", "/healthz", "", http.StatusOK},
		{"healthz suffix on a wildcard route is not exempt", "/files/healthz", "", http.StatusForbidden},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, tt.path, nil)
			if tt.secret != "" {
				req.Header.Set(OriginSecretHeader, tt.secret)
			}
			require.Equal(t, tt.want, serve(server, req).Code)
		})
	}

	t.Run("CORS preflight needs no secret", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodOptions, "/test", nil)
		req.Header.Set(echo.HeaderOrigin, "http://localhost:3000")
		req.Header.Set(echo.HeaderAccessControlRequestMethod, http.MethodGet)
		require.Equal(t, http.StatusNoContent, serve(server, req).Code)
	})
}

func TestRateLimit_HealthzIsExempt(t *testing.T) {
	server := newTestServer(t, func(c *EchoServerConfig) {
		c.RateLimitPerSecond = 0.001
		c.RateLimitBurst = 1
	})

	for range 5 {
		require.Equal(t, http.StatusOK, serve(server, httptest.NewRequest(http.MethodGet, "/healthz", nil)).Code)
	}
	// Health checks don't use up the client's limit either.
	require.Equal(t, http.StatusOK, serve(server, httptest.NewRequest(http.MethodGet, "/test", nil)).Code)
}
