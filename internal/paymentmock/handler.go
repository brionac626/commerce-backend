package paymentmocksvc

import (
	"crypto/subtle"
	_ "embed"
	"encoding/json"
	"html/template"
	"net/http"

	"github.com/labstack/echo/v4"

	mockadapter "github.com/brionac626/commerce-backend/internal/adapters/paymentmock"
	"github.com/brionac626/commerce-backend/internal/platform"
)

//go:embed checkout.html
var checkoutHTML string

var checkoutTmpl = template.Must(template.New("checkout").Parse(checkoutHTML))

// SimulateRequest matches OpenAPI SimulatePaymentRequest.
type SimulateRequest struct {
	Action string `json:"action"`
}

// Handler binds all payment-mock-service routes matching specs/payment-mock.openapi.yaml.
type Handler struct {
	service        *Service
	merchantAPIKey string
	version        string
}

func NewHandler(service *Service, merchantAPIKey, version string) *Handler {
	return &Handler{
		service:        service,
		merchantAPIKey: merchantAPIKey,
		version:        version,
	}
}

func (h *Handler) RegisterRoutes(e *echo.Echo) {
	e.GET("/healthz", h.healthz)

	merchant := e.Group("/api/v1", h.requireMerchantAPIKey())
	merchant.POST("/sessions", h.createSession)
	merchant.GET("/sessions/:sessionId", h.getSession)
	merchant.POST("/refunds", h.createRefund)

	e.GET("/checkout/:sessionId", h.renderCheckoutPage)
	e.POST("/api/v1/sessions/:sessionId/simulate", h.simulate)
}

func (h *Handler) requireMerchantAPIKey() echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			got := c.Request().Header.Get(mockadapter.HeaderAPIKey)
			if got == "" || subtle.ConstantTimeCompare([]byte(got), []byte(h.merchantAPIKey)) != 1 {
				return platform.Unauthorized("invalid-merchant-api-key", "缺少或錯誤的 X-Merchant-Api-Key")
			}
			return next(c)
		}
	}
}

func (h *Handler) healthz(c echo.Context) error {
	return c.JSON(http.StatusOK, platform.HealthStatus{
		Status:  "ok",
		Service: "payment-mock-service",
		Version: h.version,
	})
}

func (h *Handler) createSession(c echo.Context) error {
	var req CreateSessionInput
	if err := c.Bind(&req); err != nil {
		return platform.ValidationError("請求 JSON 格式不正確")
	}
	sess, err := h.service.CreateSession(c.Request().Context(), req)
	if err != nil {
		return err
	}
	return c.JSON(http.StatusCreated, sess)
}

func (h *Handler) getSession(c echo.Context) error {
	sess, err := h.service.GetSession(c.Request().Context(), c.Param("sessionId"))
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, sess)
}

func (h *Handler) createRefund(c echo.Context) error {
	var req CreateRefundInput
	if err := c.Bind(&req); err != nil {
		return platform.ValidationError("請求 JSON 格式不正確")
	}
	rec, err := h.service.CreateRefund(c.Request().Context(), req)
	if err != nil {
		return err
	}
	return c.JSON(http.StatusAccepted, rec)
}

func (h *Handler) simulate(c echo.Context) error {
	var req SimulateRequest
	if err := c.Bind(&req); err != nil {
		return platform.ValidationError("請求 JSON 格式不正確")
	}
	resp, err := h.service.Simulate(c.Request().Context(), c.Param("sessionId"), req.Action)
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, resp)
}

type checkoutViewData struct {
	SessionDTO
	BadgeClass    string
	StatusIcon    string
	SessionIDJSON template.JS
}

func (h *Handler) renderCheckoutPage(c echo.Context) error {
	sess, err := h.service.GetSession(c.Request().Context(), c.Param("sessionId"))
	if err != nil {
		return err
	}
	badgeClass := "warn"
	statusIcon := "○"
	switch sess.Status {
	case StatusSucceeded:
		badgeClass = "ok"
		statusIcon = "✓"
	case StatusFailed, StatusExpired:
		badgeClass = "err"
		statusIcon = "✕"
	case StatusRefunded:
		badgeClass = "warn"
		statusIcon = "↻"
	}
	idJSON, _ := json.Marshal(sess.SessionID)

	c.Response().Header().Set(echo.HeaderContentType, echo.MIMETextHTMLCharsetUTF8)
	c.Response().WriteHeader(http.StatusOK)
	return checkoutTmpl.Execute(c.Response().Writer, checkoutViewData{
		SessionDTO:    sess,
		BadgeClass:    badgeClass,
		StatusIcon:    statusIcon,
		SessionIDJSON: template.JS(idJSON),
	})
}
