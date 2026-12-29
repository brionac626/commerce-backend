package catalog

import (
	"net/http"
	"strconv"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"

	"github.com/brionac626/commerce-backend/internal/platform"
)

// Handler binds public and admin catalog routes on Echo v4.
type Handler struct {
	service *Service
}

func NewHandler(service *Service) *Handler {
	return &Handler{service: service}
}

func (h *Handler) RegisterPublicRoutes(e *echo.Echo) {
	e.GET("/api/v1/categories", h.listPublicCategories)
	e.GET("/api/v1/products", h.listPublicProducts)
	e.GET("/api/v1/products/:slug", h.getProductBySlug)
}

func (h *Handler) RegisterAdminRoutes(adminGroup *echo.Group) {
	adminGroup.GET("/categories", h.adminListCategories)
	adminGroup.POST("/categories", h.adminCreateCategory)
	adminGroup.PUT("/categories/:categoryId", h.adminUpdateCategory)
	adminGroup.DELETE("/categories/:categoryId", h.adminDeleteCategory)

	adminGroup.GET("/products", h.adminListProducts)
	adminGroup.POST("/products", h.adminCreateProduct)
	adminGroup.GET("/products/:productId", h.adminGetProduct)
	adminGroup.PUT("/products/:productId", h.adminUpdateProduct)
	adminGroup.DELETE("/products/:productId", h.adminDeleteProduct)
}

func (h *Handler) listPublicCategories(c echo.Context) error {
	items, err := h.service.ListCategories(c.Request().Context(), true)
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, map[string]any{"items": items})
}

func (h *Handler) listPublicProducts(c echo.Context) error {
	page := parseIntQuery(c, "page", 1, 1, 100000)
	pageSize := parseIntQuery(c, "pageSize", 20, 1, 50)
	sortMode := c.QueryParam("sort")
	if sortMode == "" {
		sortMode = "newest"
	}

	var minPrice, maxPrice *int64
	if raw := c.QueryParam("minPrice"); raw != "" {
		v, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || v < 0 {
			return platform.ValidationError("minPrice 必須為非負整數")
		}
		minPrice = &v
	}
	if raw := c.QueryParam("maxPrice"); raw != "" {
		v, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || v < 0 {
			return platform.ValidationError("maxPrice 必須為非負整數")
		}
		maxPrice = &v
	}

	resp, err := h.service.ListProducts(c.Request().Context(), ProductListFilter{
		CategorySlug: c.QueryParam("category"),
		Query:        c.QueryParam("q"),
		MinPrice:     minPrice,
		MaxPrice:     maxPrice,
		Sort:         sortMode,
		Page:         page,
		PageSize:     pageSize,
		OnlyActive:   true,
	})
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, resp)
}

func (h *Handler) getProductBySlug(c echo.Context) error {
	product, err := h.service.GetProductBySlug(c.Request().Context(), c.Param("slug"))
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, product)
}

func (h *Handler) adminListCategories(c echo.Context) error {
	items, err := h.service.ListCategories(c.Request().Context(), false)
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, map[string]any{"items": items})
}

func (h *Handler) adminCreateCategory(c echo.Context) error {
	var input CategoryInput
	if err := c.Bind(&input); err != nil {
		return platform.ValidationError("請求 JSON 格式不正確")
	}
	item, err := h.service.CreateCategory(c.Request().Context(), input)
	if err != nil {
		return err
	}
	return c.JSON(http.StatusCreated, item)
}

func (h *Handler) adminUpdateCategory(c echo.Context) error {
	id, err := uuid.Parse(c.Param("categoryId"))
	if err != nil {
		return platform.ValidationError("categoryId 格式不正確")
	}
	var input CategoryInput
	if err := c.Bind(&input); err != nil {
		return platform.ValidationError("請求 JSON 格式不正確")
	}
	item, err := h.service.UpdateCategory(c.Request().Context(), id, input)
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, item)
}

func (h *Handler) adminDeleteCategory(c echo.Context) error {
	id, err := uuid.Parse(c.Param("categoryId"))
	if err != nil {
		return platform.ValidationError("categoryId 格式不正確")
	}
	if err := h.service.DeleteCategory(c.Request().Context(), id); err != nil {
		return err
	}
	return c.NoContent(http.StatusNoContent)
}

func (h *Handler) adminListProducts(c echo.Context) error {
	page := parseIntQuery(c, "page", 1, 1, 100000)
	pageSize := parseIntQuery(c, "pageSize", 20, 1, 100)
	status := c.QueryParam("status")
	if status != "" && status != "draft" && status != "active" && status != "archived" {
		return platform.ValidationError("status 必須為 draft、active 或 archived")
	}
	resp, err := h.service.ListProducts(c.Request().Context(), ProductListFilter{
		Status:     status,
		Query:      c.QueryParam("q"),
		Sort:       "newest",
		Page:       page,
		PageSize:   pageSize,
		OnlyActive: false,
	})
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, resp)
}

func (h *Handler) adminCreateProduct(c echo.Context) error {
	var input ProductInput
	if err := c.Bind(&input); err != nil {
		return platform.ValidationError("請求 JSON 格式不正確")
	}
	item, err := h.service.CreateProduct(c.Request().Context(), input)
	if err != nil {
		return err
	}
	return c.JSON(http.StatusCreated, item)
}

func (h *Handler) adminGetProduct(c echo.Context) error {
	id, err := uuid.Parse(c.Param("productId"))
	if err != nil {
		return platform.ValidationError("productId 格式不正確")
	}
	item, err := h.service.GetProductByID(c.Request().Context(), id)
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, item)
}

func (h *Handler) adminUpdateProduct(c echo.Context) error {
	id, err := uuid.Parse(c.Param("productId"))
	if err != nil {
		return platform.ValidationError("productId 格式不正確")
	}
	var input ProductInput
	if err := c.Bind(&input); err != nil {
		return platform.ValidationError("請求 JSON 格式不正確")
	}
	item, err := h.service.UpdateProduct(c.Request().Context(), id, input)
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, item)
}

func (h *Handler) adminDeleteProduct(c echo.Context) error {
	id, err := uuid.Parse(c.Param("productId"))
	if err != nil {
		return platform.ValidationError("productId 格式不正確")
	}
	if err := h.service.DeleteProduct(c.Request().Context(), id); err != nil {
		return err
	}
	return c.NoContent(http.StatusNoContent)
}

func parseIntQuery(c echo.Context, key string, fallback, minVal, maxVal int) int {
	raw := c.QueryParam(key)
	if raw == "" {
		return fallback
	}
	v, err := strconv.Atoi(raw)
	if err != nil || v < minVal {
		return fallback
	}
	if v > maxVal {
		return maxVal
	}
	return v
}
