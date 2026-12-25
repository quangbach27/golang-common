package http

import (
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/labstack/echo/v5"

	"github.com/quangbach27/golang-common"
	"github.com/quangbach27/golang-common/log"
)

func EchoErrorHandler(c *echo.Context, err error) {
	ctx := c.Request().Context()
	logger := log.FromContext(ctx)

	httpErrorResponse, httpStatus := httpErrorResponseFromErr(err)

	// Client errors are expected, only server errors need attention.
	level := slog.LevelInfo
	if httpStatus >= http.StatusInternalServerError {
		level = slog.LevelError
	}

	// Log before the committed check: this is the only place the error is logged.
	logger.Log(ctx, level, "Handling HTTP error", "error", err)

	if echoResp, unwrapErr := echo.UnwrapResponse(c.Response()); unwrapErr == nil && echoResp.Committed {
		return
	}

	if err := c.JSON(httpStatus, httpErrorResponse); err != nil {
		logger.Error("Failed to send error response", "error", err)
	}
}

type HttpErrorResponse struct {
	Message string            `json:"message"`
	Slug    string            `json:"slug"`
	Details []HttpErrorDetail `json:"details,omitempty"`
}

type HttpErrorDetail struct {
	EntityType string `json:"entity_type,omitempty"`
	EntityID   string `json:"entity_id,omitempty"`
	ErrorSlug  string `json:"error_slug,omitempty"`
	Message    string `json:"message,omitempty"`
}

func httpErrorResponseFromErr(err error) (HttpErrorResponse, int) {
	publicError := "something went wrong, please try again later"
	statusCode := http.StatusInternalServerError
	errorSlug := "internal_server_error"

	// Echo's built-in errors (ErrNotFound, ErrMethodNotAllowed...) are not *echo.HTTPError, so match the interface.
	var sc echo.HTTPStatusCoder
	if errors.As(err, &sc) && sc.StatusCode() != 0 {
		statusCode = sc.StatusCode()
		publicError = http.StatusText(statusCode)
		errorSlug = strings.ToLower(strings.ReplaceAll(publicError, " ", "_"))

		return HttpErrorResponse{
			Slug:    errorSlug,
			Message: publicError,
		}, statusCode
	}

	var commonErr common.Error
	if errors.As(err, &commonErr) {
		if commonErr.PublicError != "" {
			publicError = commonErr.PublicError
		}
		if commonErr.ErrorSlug != "" {
			errorSlug = commonErr.ErrorSlug
		}
		if commonErr.HttpErrorCode != 0 {
			statusCode = commonErr.HttpErrorCode
		}
	}

	httpDetails := make([]HttpErrorDetail, 0, len(commonErr.Details))
	for _, detail := range commonErr.Details {
		httpDetails = append(httpDetails, HttpErrorDetail(detail))
	}

	return HttpErrorResponse{
		Slug:    errorSlug,
		Message: publicError,
		Details: httpDetails,
	}, statusCode
}
