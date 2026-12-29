package admin

import (
	"net/http"
	"strconv"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"

	"github.com/brionac626/commerce-backend/internal/modules/order"
	"github.com/brionac626/commerce-backend/internal/platform"
)

// ShipRequest matches OpenAPI /admin/orders/{orderId}/ship request body.
type ShipRequest struct {
	Carrier        string `json:"carrier"`
	TrackingNumber string `json:"trackingNumber"`
}

// CancelRequest matches OpenAPI /admin/orders/{orderId}/cancel request body.
type CancelRequest struct {
	Reason string `json:"reason"`
}

// RefundRequest matches OpenAPI /admin/orders/{orderId}/refund request body.
type RefundRequest struct {
	Reason string `json:"reason"`
}

// Handler binds admin order management and dashboard KPI summary routes.
type Handler struct {
	orders *order.Service
}

func NewHandler(orders *order.Service) *Handler {
	return &Handler{orders: orders}
}

func (h *Handler) RegisterAdminRoutes(adminGroup *echo.Group) {
	adminGroup.GET("/orders", h.listOrders)
	adminGroup.GET("/orders/:orderId", h.getOrder)
	adminGroup.POST("/orders/:orderId/ship", h.shipOrder)
	adminGroup.POST("/orders/:orderId/cancel", h.cancelOrder)
	adminGroup.POST("/orders/:orderId/refund", h.refundOrder)
	adminGroup.GET("/dashboard/summary", h.dashboardSummary)
}

func (h *Handler) listOrders(c echo.Context) error {
	page := parsePositiveInt(c.QueryParam("page"), 1, 100000)
	pageSize := parsePositiveInt(c.QueryParam("pageSize"), 20, 100)
	resp, err := h.orders.ListAdminOrders(c.Request().Context(), c.QueryParam("status"), c.QueryParam("q"), page, pageSize)
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, resp)
}

func (h *Handler) getOrder(c echo.Context) error {
	id, err := uuid.Parse(c.Param("orderId"))
	if err != nil {
		return platform.ValidationError("orderId 格式不正確")
	}
	dto, err := h.orders.GetAdminOrder(c.Request().Context(), id)
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, dto)
}

func (h *Handler) shipOrder(c echo.Context) error {
	id, err := uuid.Parse(c.Param("orderId"))
	if err != nil {
		return platform.ValidationError("orderId 格式不正確")
	}
	var req ShipRequest
	if err := c.Bind(&req); err != nil {
		return platform.ValidationError("請求 JSON 格式不正確")
	}
	dto, err := h.orders.ShipOrder(c.Request().Context(), id, req.Carrier, req.TrackingNumber)
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, dto)
}

func (h *Handler) cancelOrder(c echo.Context) error {
	id, err := uuid.Parse(c.Param("orderId"))
	if err != nil {
		return platform.ValidationError("orderId 格式不正確")
	}
	var req CancelRequest
	_ = c.Bind(&req) // request body is optional per OpenAPI spec
	dto, err := h.orders.CancelOrderByAdmin(c.Request().Context(), id, req.Reason)
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, dto)
}

func (h *Handler) refundOrder(c echo.Context) error {
	id, err := uuid.Parse(c.Param("orderId"))
	if err != nil {
		return platform.ValidationError("orderId 格式不正確")
	}
	var req RefundRequest
	if err := c.Bind(&req); err != nil {
		return platform.ValidationError("請求 JSON 格式不正確")
	}
	dto, err := h.orders.RefundOrder(c.Request().Context(), id, req.Reason)
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, dto)
}

func (h *Handler) dashboardSummary(c echo.Context) error {
	summary, err := h.orders.GetDashboardSummary(c.Request().Context())
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, summary)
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
