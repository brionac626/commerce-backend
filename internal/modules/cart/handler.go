package cart

import (
	"net/http"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"

	"github.com/brionac626/commerce-backend/internal/modules/auth"
	"github.com/brionac626/commerce-backend/internal/platform"
)

// UpsertItemRequest matches OpenAPI UpsertCartItemRequest.
type UpsertItemRequest struct {
	SkuID    uuid.UUID `json:"skuId"`
	Quantity int32     `json:"quantity"`
}

// MergeCartRequest accepts guest LocalStorage items to merge on login.
type MergeCartRequest struct {
	Items []MergeItem `json:"items"`
}

// Handler binds Echo v4 routes for cart operations.
type Handler struct {
	service *Service
}

func NewHandler(service *Service) *Handler {
	return &Handler{service: service}
}

func (h *Handler) RegisterRoutes(e *echo.Echo, requireAuth echo.MiddlewareFunc) {
	g := e.Group("/api/v1/cart", requireAuth)
	g.GET("", h.getCart)
	g.PUT("/items", h.upsertItem)
	g.DELETE("/items/:skuId", h.removeItem)
	g.POST("/merge", h.mergeCart)
}

func (h *Handler) getCart(c echo.Context) error {
	userID, ok := auth.UserIDFromContext(c)
	if !ok {
		return platform.Unauthorized("missing-auth", "請先登入")
	}
	dto, err := h.service.GetCart(c.Request().Context(), userID)
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, dto)
}

func (h *Handler) upsertItem(c echo.Context) error {
	userID, ok := auth.UserIDFromContext(c)
	if !ok {
		return platform.Unauthorized("missing-auth", "請先登入")
	}
	var req UpsertItemRequest
	if err := c.Bind(&req); err != nil {
		return platform.ValidationError("請求 JSON 格式不正確")
	}
	if req.SkuID == uuid.Nil {
		return platform.ValidationError("skuId 為必填欄位")
	}
	dto, err := h.service.UpsertItem(c.Request().Context(), userID, req.SkuID, req.Quantity)
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, dto)
}

func (h *Handler) removeItem(c echo.Context) error {
	userID, ok := auth.UserIDFromContext(c)
	if !ok {
		return platform.Unauthorized("missing-auth", "請先登入")
	}
	skuID, err := uuid.Parse(c.Param("skuId"))
	if err != nil {
		return platform.ValidationError("skuId 格式不正確")
	}
	dto, err := h.service.RemoveItem(c.Request().Context(), userID, skuID)
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, dto)
}

func (h *Handler) mergeCart(c echo.Context) error {
	userID, ok := auth.UserIDFromContext(c)
	if !ok {
		return platform.Unauthorized("missing-auth", "請先登入")
	}
	var req MergeCartRequest
	if err := c.Bind(&req); err != nil {
		return platform.ValidationError("請求 JSON 格式不正確")
	}
	dto, err := h.service.MergeGuestCart(c.Request().Context(), userID, req.Items)
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, dto)
}
