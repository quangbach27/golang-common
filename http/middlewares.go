package http

import (
	"crypto/sha256"
	"crypto/subtle"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"time"
	"uuid"

	"github.com/labstack/echo/v5"
	"github.com/labstack/echo/v5/middleware"

	"github.com/quangbach27/golang-common/log"
)

const (
	TestNameHeader          = "TestName"
	CorrelationIDHttpHeader = "Correlation-ID"
	OriginSecretHeader      = "X-Origin-Secret"

	healthzPath = "/healthz"

	// ipv6LimitPrefixBits groups IPv6 clients by /64, the block a single client typically controls.
	ipv6LimitPrefixBits = 64
)

func useMiddlewares(e *echo.Echo, config *EchoServerConfig) {
	middlewares := []echo.MiddlewareFunc{
		// CORS runs first: browsers can only read error responses (403, 429...) that carry CORS headers.
		corsMiddleware(config.AllowedOrigins),
		// Correlation-ID runs before the request log, which reads the logger from the context.
		correlationIDMiddleware,
		// Everything below is inside requestLogMiddleware, so rejections, timeouts (503)
		// and panics (500) reach it as their final errors.
		requestLogMiddleware,
	}

	if config.OriginSecret != "" {
		middlewares = append(middlewares, originSecretMiddleware(config.OriginSecret))
	}
	if config.RateLimitPerSecond > 0 {
		middlewares = append(middlewares, rateLimitMiddleware(config))
	}

	middlewares = append(middlewares,
		middleware.BodyLimit(config.MaxBodyBytes),
		middleware.ContextTimeout(10*time.Second),
		middleware.Recover(),
	)

	e.Use(middlewares...)
}

func correlationIDMiddleware(next echo.HandlerFunc) echo.HandlerFunc {
	return func(c *echo.Context) error {
		req := c.Request()
		ctx := req.Context()

		reqCorrelationID := req.Header.Get(CorrelationIDHttpHeader)
		if reqCorrelationID == "" {
			reqCorrelationID = uuid.NewV4().String()
		}

		logger := slog.With("correlation_id", reqCorrelationID)

		if testName := c.Request().Header.Get(TestNameHeader); testName != "" {
			logger = logger.With("test_name", testName)
		}

		ctx = log.ToContext(ctx, logger)
		ctx = ContextWithCorrelationID(ctx, reqCorrelationID)
		c.SetRequest(req.WithContext(ctx))
		c.Response().Header().Set(CorrelationIDHttpHeader, reqCorrelationID)

		return next(c)
	}
}

// isHealthz matches the registered route pattern, not the URL, so a catch-all route can't be used as a bypass.
func isHealthz(c *echo.Context) bool {
	return c.Path() == healthzPath
}

// originSecretMiddleware rejects requests that did not come through the proxy that knows the secret.
func originSecretMiddleware(secret string) echo.MiddlewareFunc {
	// Hashing gives equal-length inputs, so the comparison doesn't leak the secret's length.
	want := sha256.Sum256([]byte(secret))

	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c *echo.Context) error {
			if isHealthz(c) {
				return next(c)
			}

			got := sha256.Sum256([]byte(c.Request().Header.Get(OriginSecretHeader)))
			if subtle.ConstantTimeCompare(got[:], want[:]) != 1 {
				return echo.ErrForbidden
			}

			return next(c)
		}
	}
}

func rateLimitMiddleware(config *EchoServerConfig) echo.MiddlewareFunc {
	return middleware.RateLimiterWithConfig(middleware.RateLimiterConfig{
		Skipper: isHealthz,
		Store: middleware.NewRateLimiterMemoryStoreWithConfig(middleware.RateLimiterMemoryStoreConfig{
			Rate:  config.RateLimitPerSecond,
			Burst: config.RateLimitBurst,
		}),
		IdentifierExtractor: func(c *echo.Context) (string, error) {
			return clientIPKey(c.Request(), config.ClientIPHeader), nil
		},
	})
}

// clientIPKey returns the rate limiter key of the client: its IPv4 address or its IPv6 /64 prefix.
// The peer address is used when header is empty, or is not exactly one valid IP address in the request.
func clientIPKey(req *http.Request, header string) string {
	if header != "" {
		if values := req.Header.Values(header); len(values) == 1 {
			if addr, err := netip.ParseAddr(values[0]); err == nil {
				return ipKey(addr)
			}
		}
	}

	host, _, err := net.SplitHostPort(req.RemoteAddr)
	if err != nil {
		host = req.RemoteAddr
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return host
	}

	return ipKey(addr)
}

func ipKey(addr netip.Addr) string {
	addr = addr.Unmap().WithZone("")
	if addr.Is4() {
		return addr.String()
	}

	return netip.PrefixFrom(addr, ipv6LimitPrefixBits).Masked().String()
}

func corsMiddleware(allowedOrigins []string) echo.MiddlewareFunc {
	corsConfig := middleware.CORSConfig{
		AllowMethods: []string{
			http.MethodGet,
			http.MethodPost,
			http.MethodPut,
			http.MethodPatch,
			http.MethodDelete,
			http.MethodOptions,
		},
		AllowHeaders: []string{
			echo.HeaderOrigin,
			echo.HeaderContentType,
			echo.HeaderAccept,
			echo.HeaderAuthorization,
			CorrelationIDHttpHeader,
			TestNameHeader,
		},
		ExposeHeaders:    []string{CorrelationIDHttpHeader, echo.HeaderRetryAfter},
		AllowCredentials: true,
		MaxAge:           300,
	}

	if len(allowedOrigins) == 1 && allowedOrigins[0] == "*" {
		// Echo v5 refuses AllowOrigins=["*"] combined with AllowCredentials=true (insecure combination
		// per the CORS spec). UnsafeAllowOriginFunc reflects the request's own Origin back, which is
		// wire-compatible with the old AllowOrigins=["*"] behavior while satisfying that guard.
		slog.Warn("UNSAFE CORS config: all origins allowed with credentials, request Origin is reflected back")
		corsConfig.UnsafeAllowOriginFunc = func(_ *echo.Context, origin string) (string, bool, error) {
			return origin, true, nil
		}
	} else {
		corsConfig.AllowOrigins = allowedOrigins
	}

	return middleware.CORSWithConfig(corsConfig)
}

func requestLogMiddleware(next echo.HandlerFunc) echo.HandlerFunc {
	return func(c *echo.Context) error {
		start := time.Now()
		err := next(c)
		duration := time.Since(start)

		ctx := c.Request().Context()

		status := http.StatusOK
		committed := false
		if echoResp, unwrapErr := echo.UnwrapResponse(c.Response()); unwrapErr == nil {
			status = echoResp.Status
			committed = echoResp.Committed
		}
		// The error handler runs after this middleware, so resolve the status it will send.
		if err != nil && !committed {
			_, status = httpErrorResponseFromErr(err)
		}

		// Healthy health checks are noise; failing ones are still logged.
		if c.Request().URL.Path == healthzPath && status < http.StatusBadRequest {
			return err
		}

		// The error itself is logged by EchoErrorHandler, with the same correlation_id.
		log.FromContext(ctx).With(
			"URI", c.Request().RequestURI,
			"status", status,
			"method", c.Request().Method,
			"duration", duration.String(),
		).Info("Request done")
		return err
	}
}
