package platform

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/labstack/echo/v4"
	"github.com/labstack/echo/v4/middleware"
)

const ProblemContentType = "application/problem+json"

// ProblemDetail implements RFC 7807 error responses matching OpenAPI specs.
type ProblemDetail struct {
	Type     string `json:"type"`
	Title    string `json:"title"`
	Status   int    `json:"status"`
	Detail   string `json:"detail"`
	Instance string `json:"instance,omitempty"`
	TraceID  string `json:"traceId,omitempty"`
}

// AppError represents a structured domain or HTTP error mapped to RFC 7807.
type AppError struct {
	Status int
	Type   string
	Title  string
	Detail string
}

func (e *AppError) Error() string {
	return fmt.Sprintf("%d %s: %s", e.Status, e.Title, e.Detail)
}

func NewAppError(status int, slug, title, detail string) *AppError {
	return &AppError{
		Status: status,
		Type:   "https://commerce.local/problems/" + slug,
		Title:  title,
		Detail: detail,
	}
}

func BadRequest(slug, detail string) *AppError {
	return NewAppError(http.StatusBadRequest, slug, "Bad Request", detail)
}

func Unauthorized(slug, detail string) *AppError {
	return NewAppError(http.StatusUnauthorized, slug, "Unauthorized", detail)
}

func Forbidden(slug, detail string) *AppError {
	return NewAppError(http.StatusForbidden, slug, "Forbidden", detail)
}

func NotFound(slug, detail string) *AppError {
	return NewAppError(http.StatusNotFound, slug, "Not Found", detail)
}

func Conflict(slug, detail string) *AppError {
	return NewAppError(http.StatusConflict, slug, "Conflict", detail)
}

func ValidationError(detail string) *AppError {
	return NewAppError(http.StatusUnprocessableEntity, "validation-error", "Validation Error", detail)
}

func ServiceUnavailable(slug, detail string) *AppError {
	return NewAppError(http.StatusServiceUnavailable, slug, "Service Unavailable", detail)
}

// WriteProblem writes an RFC 7807 JSON response.
func WriteProblem(c echo.Context, problem ProblemDetail) error {
	c.Response().Header().Set(echo.HeaderContentType, ProblemContentType)
	return c.JSON(problem.Status, problem)
}

// NewHTTPErrorHandler returns an Echo error handler producing RFC 7807 ProblemDetail payloads.
func NewHTTPErrorHandler(logger *slog.Logger) echo.HTTPErrorHandler {
	return func(err error, c echo.Context) {
		if c.Response().Committed {
			return
		}
		traceID := c.Response().Header().Get(echo.HeaderXRequestID)
		if traceID == "" {
			traceID = c.Request().Header.Get(echo.HeaderXRequestID)
		}

		problem := ProblemDetail{
			Type:     "https://commerce.local/problems/internal-error",
			Title:    http.StatusText(http.StatusInternalServerError),
			Status:   http.StatusInternalServerError,
			Detail:   "An unexpected internal error occurred.",
			Instance: c.Request().URL.Path,
			TraceID:  traceID,
		}

		var appErr *AppError
		var httpErr *echo.HTTPError
		switch {
		case errors.As(err, &appErr):
			problem.Type = appErr.Type
			problem.Title = appErr.Title
			problem.Status = appErr.Status
			problem.Detail = appErr.Detail
		case errors.As(err, &httpErr):
			problem.Status = httpErr.Code
			problem.Title = http.StatusText(httpErr.Code)
			problem.Type = fmt.Sprintf("https://commerce.local/problems/http-%d", httpErr.Code)
			if msg, ok := httpErr.Message.(string); ok && msg != "" {
				problem.Detail = msg
			} else {
				problem.Detail = http.StatusText(httpErr.Code)
			}
		default:
			logger.Error("unhandled http error",
				"error", err,
				"path", c.Request().URL.Path,
				"method", c.Request().Method,
				"trace_id", traceID,
			)
		}

		if c.Request().Method == http.MethodHead {
			_ = c.NoContent(problem.Status)
			return
		}
		if writeErr := WriteProblem(c, problem); writeErr != nil {
			logger.Error("failed to write problem detail", "error", writeErr)
		}
	}
}

// NewEchoServer initializes Echo v4 with RequestID, Recover, CORS, slog request logging, and RFC 7807 errors.
func NewEchoServer(logger *slog.Logger, corsOrigins []string) *echo.Echo {
	e := echo.New()
	e.HideBanner = true
	e.HidePort = true
	e.HTTPErrorHandler = NewHTTPErrorHandler(logger)

	e.Use(middleware.RequestID())
	e.Use(middleware.Recover())
	e.Use(middleware.CORSWithConfig(middleware.CORSConfig{
		AllowOrigins: corsOrigins,
		AllowMethods: []string{
			http.MethodGet,
			http.MethodHead,
			http.MethodPut,
			http.MethodPatch,
			http.MethodPost,
			http.MethodDelete,
			http.MethodOptions,
		},
		AllowHeaders: []string{
			echo.HeaderOrigin,
			echo.HeaderContentType,
			echo.HeaderAccept,
			echo.HeaderAuthorization,
			"Idempotency-Key",
			"X-Request-Id",
		},
		ExposeHeaders: []string{"X-Request-Id"},
	}))
	e.Use(middleware.RequestLoggerWithConfig(middleware.RequestLoggerConfig{
		LogStatus:    true,
		LogURI:       true,
		LogMethod:    true,
		LogLatency:   true,
		LogRequestID: true,
		LogError:     true,
		LogValuesFunc: func(c echo.Context, v middleware.RequestLoggerValues) error {
			level := slog.LevelInfo
			if v.Status >= 500 {
				level = slog.LevelError
			} else if v.Status >= 400 {
				level = slog.LevelWarn
			}
			logger.Log(c.Request().Context(), level, "http request",
				"method", v.Method,
				"uri", v.URI,
				"status", v.Status,
				"latency_ms", v.Latency.Milliseconds(),
				"request_id", v.RequestID,
			)
			return nil
		},
	}))

	return e
}
