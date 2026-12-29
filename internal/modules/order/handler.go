package order

import (
	"io"
	"net/http"
	"strconv"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"

	"github.com/brionac626/commerce-backend/internal/adapters/paymentmock"
	"github.com/brionac626/commerce-backend/internal/modules/auth"
	"github.com/brionac626/commerce-backend/internal/platform"
)

// CreateOrderRequest matches OpenAPI CreateOrderRequest schema.
type CreateOrderRequest struct {
	ShippingAddress ShippingAddress `json:"shippingAddress"`
	CustomerNote    string          `json:"customerNote"`
	ReturnURL       string          `json:"returnUrl"`
}

// Handler binds customer order and payment webhook routes on Echo v4.
type Handler struct {
	service *Service
}

func NewHandler(service *Service) *Handler {
	return &Handler{service: service}
}

func (h *Handler) RegisterRoutes(e *echo.Echo, requireAuth echo.MiddlewareFunc) {
	orders := e.Group("/api/v1/orders", requireAuth)
	orders.POST("", h.createOrder)
	orders.GET("", h.listMyOrders)
	orders.GET("/:orderId", h.getMyOrder)

	e.POST("/api/v1/webhooks/payment", h.paymentWebhook)
}

func (h *Handler) createOrder(c echo.Context) error {
	userID, ok := auth.UserIDFromContext(c)
	if !ok {
		return platform.Unauthorized("missing-auth", "請先登入")
	}
	var req CreateOrderRequest
	if err := c.Bind(&req); err != nil {
		return platform.ValidationError("請求 JSON 格式不正確")
	}

	resp, err := h.service.CreateOrder(c.Request().Context(), CreateOrderInput{
		UserID:          userID,
		IdempotencyKey:  c.Request().Header.Get("Idempotency-Key"),
		ShippingAddress: req.ShippingAddress,
		CustomerNote:    req.CustomerNote,
		ReturnURL:       req.ReturnURL,
	})
	if err != nil {
		return err
	}
	return c.JSON(http.StatusCreated, resp)
}

func (h *Handler) listMyOrders(c echo.Context) error {
	userID, ok := auth.UserIDFromContext(c)
	if !ok {
		return platform.Unauthorized("missing-auth", "請先登入")
	}
	page := parsePositiveInt(c.QueryParam("page"), 1, 100000)
	pageSize := parsePositiveInt(c.QueryParam("pageSize"), 20, 50)
	resp, err := h.service.ListUserOrders(c.Request().Context(), userID, page, pageSize)
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, resp)
}

func (h *Handler) getMyOrder(c echo.Context) error {
	userID, ok := auth.UserIDFromContext(c)
	if !ok {
		return platform.Unauthorized("missing-auth", "請先登入")
	}
	orderID, err := uuid.Parse(c.Param("orderId"))
	if err != nil {
		return platform.ValidationError("orderId 格式不正確")
	}
	dto, err := h.service.GetUserOrder(c.Request().Context(), userID, orderID)
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, dto)
}

func (h *Handler) paymentWebhook(c echo.Context) error {
	rawBody, err := io.ReadAll(io.LimitReader(c.Request().Body, 1<<20))
	if err != nil {
		return platform.BadRequest("invalid-body", "無法讀取 Webhook 請求內容")
	}
	headers := map[string]string{
		paymentmock.HeaderSignature: c.Request().Header.Get(paymentmock.HeaderSignature),
		paymentmock.HeaderEventID:   c.Request().Header.Get(paymentmock.HeaderEventID),
	}
	ack, err := h.service.HandlePaymentWebhook(c.Request().Context(), rawBody, headers)
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, ack)
}

func parsePositiveInt(raw string, fallback, maxVal int) int {
	if raw == "" {
		return fallback
	}
	v, err := strconv.Atoi(raw)
	if err != nil || v < 1 {
		return fallback
	}
	if v > maxVal {
		return maxVal
	}
	return v
}
