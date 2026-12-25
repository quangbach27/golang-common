package http

import (
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/require"

	"github.com/quangbach27/golang-common/http/auth"
)

func validConfig() *EchoServerConfig {
	c := &EchoServerConfig{}
	c.setDefault()
	return c
}

func TestEchoServerConfig_Validate(t *testing.T) {
	tests := []struct {
		name      string
		mutate    func(c *EchoServerConfig)
		wantErr   bool
		wantParts []string
	}{
		{
			name:    "defaults are valid",
			mutate:  func(c *EchoServerConfig) {},
			wantErr: false,
		},
		{
			name: "port too low",
			mutate: func(c *EchoServerConfig) {
				c.Port = 0
			},
			wantErr:   true,
			wantParts: []string{"port must be between 1 and 65535"},
		},
		{
			name: "port too high",
			mutate: func(c *EchoServerConfig) {
				c.Port = 70000
			},
			wantErr:   true,
			wantParts: []string{"port must be between 1 and 65535"},
		},
		{
			name: "negative graceful timeout",
			mutate: func(c *EchoServerConfig) {
				c.GracefulTimeout = -time.Second
			},
			wantErr:   true,
			wantParts: []string{"graceful timeout must be positive"},
		},
		{
			name: "zero idle timeout",
			mutate: func(c *EchoServerConfig) {
				c.IdleTimeout = 0
			},
			wantErr:   true,
			wantParts: []string{"idle timeout must be positive"},
		},
		{
			name: "zero read header timeout",
			mutate: func(c *EchoServerConfig) {
				c.ReadHeaderTimeout = 0
			},
			wantErr:   true,
			wantParts: []string{"read header timeout must be positive"},
		},
		{
			name: "zero read timeout",
			mutate: func(c *EchoServerConfig) {
				c.ReadTimeout = 0
			},
			wantErr:   true,
			wantParts: []string{"read timeout must be positive"},
		},
		{
			name: "negative write timeout",
			mutate: func(c *EchoServerConfig) {
				c.WriteTimeout = -time.Second
			},
			wantErr:   true,
			wantParts: []string{"write timeout must not be negative"},
		},
		{
			name: "zero write timeout is valid",
			mutate: func(c *EchoServerConfig) {
				c.WriteTimeout = 0
			},
			wantErr: false,
		},
		{
			name: "zero max body bytes",
			mutate: func(c *EchoServerConfig) {
				c.MaxBodyBytes = 0
			},
			wantErr:   true,
			wantParts: []string{"max body bytes must be positive"},
		},
		{
			name: "negative rate limit",
			mutate: func(c *EchoServerConfig) {
				c.RateLimitPerSecond = -1
			},
			wantErr:   true,
			wantParts: []string{"rate limit per second must be a non-negative number"},
		},
		{
			name: "NaN rate limit",
			mutate: func(c *EchoServerConfig) {
				c.RateLimitPerSecond = math.NaN()
			},
			wantErr:   true,
			wantParts: []string{"rate limit per second must be a non-negative number"},
		},
		{
			name: "infinite rate limit",
			mutate: func(c *EchoServerConfig) {
				c.RateLimitPerSecond = math.Inf(1)
			},
			wantErr:   true,
			wantParts: []string{"rate limit per second must be a non-negative number"},
		},
		{
			name: "negative rate limit burst",
			mutate: func(c *EchoServerConfig) {
				c.RateLimitPerSecond = 1
				c.RateLimitBurst = -1
			},
			wantErr:   true,
			wantParts: []string{"rate limit burst must not be negative"},
		},
		{
			name: "rate limit burst without rate",
			mutate: func(c *EchoServerConfig) {
				c.RateLimitBurst = 5
			},
			wantErr:   true,
			wantParts: []string{"rate limit burst requires rate limit per second"},
		},
		{
			name: "rate limit without burst is valid",
			mutate: func(c *EchoServerConfig) {
				c.RateLimitPerSecond = 0.5
			},
			wantErr: false,
		},
		{
			name: "origin secret with whitespace",
			mutate: func(c *EchoServerConfig) {
				c.OriginSecret = "secret\n"
			},
			wantErr:   true,
			wantParts: []string{"origin secret must not have leading or trailing whitespace"},
		},
		{
			name: "empty allowed origins",
			mutate: func(c *EchoServerConfig) {
				c.AllowedOrigins = nil
			},
			wantErr:   true,
			wantParts: []string{"allowed origins must not be empty"},
		},
		{
			name: "blank allowed origin entry",
			mutate: func(c *EchoServerConfig) {
				c.AllowedOrigins = []string{"http://localhost:3000", "  "}
			},
			wantErr:   true,
			wantParts: []string{"allowed origins must not contain blank entries"},
		},
		{
			name: "wildcard origin is valid",
			mutate: func(c *EchoServerConfig) {
				c.AllowedOrigins = []string{"*"}
			},
			wantErr: false,
		},
		{
			name: "multiple violations are all reported",
			mutate: func(c *EchoServerConfig) {
				c.Port = -1
				c.GracefulTimeout = 0
				c.AllowedOrigins = nil
			},
			wantErr: true,
			wantParts: []string{
				"port must be between 1 and 65535",
				"graceful timeout must be positive",
				"allowed origins must not be empty",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := validConfig()
			tt.mutate(c)

			err := c.validate()

			if tt.wantErr && err == nil {
				t.Fatalf("expected error, got nil")
			}
			if !tt.wantErr && err != nil {
				t.Fatalf("expected no error, got: %v", err)
			}
			for _, part := range tt.wantParts {
				if !strings.Contains(err.Error(), part) {
					t.Errorf("expected error to contain %q, got: %v", part, err)
				}
			}
		})
	}
}

func TestNewEchoServer_InvalidConfig(t *testing.T) {
	_, err := NewEchoServer(func(c *EchoServerConfig) {
		c.Port = -1
	})
	if err == nil {
		t.Fatal("expected error for invalid port, got nil")
	}
	if !strings.Contains(err.Error(), "invalid config") {
		t.Errorf("expected error to be wrapped with 'invalid config', got: %v", err)
	}
}

func TestNewEchoServer_ValidConfig(t *testing.T) {
	server, err := NewEchoServer()
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}
	if server == nil {
		t.Fatal("expected non-nil server")
	}
}

func TestEchoServerConfig_Validate_Auth(t *testing.T) {
	tests := []struct {
		name   string
		auth   AuthConfig
		wantOK bool
	}{
		{
			"valid",
			AuthConfig{
				PublicPaths:    []string{"/a"},
				PublicPrefixes: []string{"/public/"},
			},
			true,
		},
		{
			"blank path",
			AuthConfig{PublicPaths: []string{""}},
			false,
		},
		{
			"path without slash",
			AuthConfig{PublicPaths: []string{"a"}},
			false,
		},
		{
			"blank prefix",
			AuthConfig{PublicPrefixes: []string{""}},
			false,
		},
		{
			"prefix without slash",
			AuthConfig{PublicPrefixes: []string{"public"}},
			false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := validConfig()
			c.AuthConfig = tt.auth
			if err := c.validate(); (err == nil) != tt.wantOK {
				t.Fatalf("validate() err = %v, wantOK %v", err, tt.wantOK)
			}
		})
	}
}

func TestNewEchoServerWithTokenVerifier_SkipPaths(t *testing.T) {
	verifier := auth.NewStubTokenVerifier().Add("my-token", &auth.Session{Subject: "user-123"})
	server, err := NewEchoServerWithTokenVerifier(verifier, func(c *EchoServerConfig) {
		c.AuthConfig = AuthConfig{
			PublicPaths:    []string{"/open"},
			PublicPrefixes: []string{"/public/"},
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	ok := func(c *echo.Context) error { return c.NoContent(http.StatusOK) }
	r := server.Router()
	r.GET("/open", ok)
	r.GET("/public/x", ok)
	r.GET("/private", ok)

	tests := []struct {
		name, path, token string
		want              int
	}{
		{
			"public path",
			"/open",
			"",
			http.StatusOK,
		},
		{
			"public prefix",
			"/public/x",
			"",
			http.StatusOK,
		},
		{
			"private no token",
			"/private",
			"",
			http.StatusUnauthorized,
		},
		{
			"private with token",
			"/private",
			"my-token",
			http.StatusOK,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, tt.path, nil)
			if tt.token != "" {
				req.Header.Set("Authorization", "Bearer "+tt.token)
			}
			rec := httptest.NewRecorder()
			server.router.ServeHTTP(rec, req)
			if rec.Code != tt.want {
				t.Fatalf("status = %d, want %d", rec.Code, tt.want)
			}
		})
	}
}

func TestEchoServerConfig_Defaults(t *testing.T) {
	c := validConfig()

	require.EqualValues(t, 1024*1024, c.MaxBodyBytes)
	require.Zero(t, c.RateLimitPerSecond)
	require.Zero(t, c.RateLimitBurst)
	require.Empty(t, c.ClientIPHeader)
	require.Empty(t, c.OriginSecret)
	require.Equal(t, 10*time.Second, c.ReadHeaderTimeout)
	require.Equal(t, 30*time.Second, c.ReadTimeout)
	require.Equal(t, 30*time.Second, c.WriteTimeout)
}

func TestEchoServerConfig_ApplyTimeouts(t *testing.T) {
	c := validConfig()
	c.IdleTimeout = 1 * time.Second
	c.ReadHeaderTimeout = 2 * time.Second
	c.ReadTimeout = 3 * time.Second
	c.WriteTimeout = 0

	// Echo presets some timeouts, they must be overridden.
	s := &http.Server{ReadTimeout: time.Minute, WriteTimeout: time.Minute}
	require.NoError(t, c.applyTimeouts(s))

	require.Equal(t, 1*time.Second, s.IdleTimeout)
	require.Equal(t, 2*time.Second, s.ReadHeaderTimeout)
	require.Equal(t, 3*time.Second, s.ReadTimeout)
	require.Zero(t, s.WriteTimeout)
}
