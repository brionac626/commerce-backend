package auth

import (
	"net/http"
	"strings"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"

	"github.com/brionac626/commerce-backend/internal/platform"
)

const (
	contextUserIDKey = "auth_user_id"
	contextRoleKey   = "auth_role"
	contextEmailKey  = "auth_email"
)

// RegisterRequest matches OpenAPI RegisterRequest.
type RegisterRequest struct {
	Email       string `json:"email"`
	Password    string `json:"password"`
	DisplayName string `json:"displayName"`
}

// LoginRequest matches OpenAPI LoginRequest.
type LoginRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

// RefreshTokenRequest matches OpenAPI RefreshTokenRequest.
type RefreshTokenRequest struct {
	RefreshToken string `json:"refreshToken"`
}

// Handler binds Echo v4 routes for authentication.
type Handler struct {
	service *Service
}

func NewHandler(service *Service) *Handler {
	return &Handler{service: service}
}

func (h *Handler) RegisterRoutes(e *echo.Echo) {
	g := e.Group("/api/v1/auth")
	g.POST("/register", h.register)
	g.POST("/login", h.login)
	g.POST("/refresh", h.refresh)
	g.GET("/me", h.me, h.RequireAuth())
}

func (h *Handler) register(c echo.Context) error {
	var req RegisterRequest
	if err := c.Bind(&req); err != nil {
		return platform.ValidationError("請求 JSON 格式不正確")
	}
	resp, err := h.service.Register(c.Request().Context(), req.Email, req.Password, req.DisplayName)
	if err != nil {
		return err
	}
	return c.JSON(http.StatusCreated, resp)
}

func (h *Handler) login(c echo.Context) error {
	var req LoginRequest
	if err := c.Bind(&req); err != nil {
		return platform.ValidationError("請求 JSON 格式不正確")
	}
	resp, err := h.service.Login(c.Request().Context(), req.Email, req.Password)
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, resp)
}

func (h *Handler) refresh(c echo.Context) error {
	var req RefreshTokenRequest
	if err := c.Bind(&req); err != nil {
		return platform.ValidationError("請求 JSON 格式不正確")
	}
	resp, err := h.service.Refresh(c.Request().Context(), req.RefreshToken)
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, resp)
}

func (h *Handler) me(c echo.Context) error {
	userID, ok := UserIDFromContext(c)
	if !ok {
		return platform.Unauthorized("missing-auth", "請先登入")
	}
	user, err := h.service.GetMe(c.Request().Context(), userID)
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, user)
}

// RequireAuth validates Bearer JWT access tokens and populates user claims on echo.Context.
func (h *Handler) RequireAuth() echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			authHeader := c.Request().Header.Get(echo.HeaderAuthorization)
			if authHeader == "" || !strings.HasPrefix(strings.ToLower(authHeader), "bearer ") {
				return platform.Unauthorized("missing-bearer-token", "缺少有效的 Bearer Token")
			}
			tokenStr := strings.TrimSpace(authHeader[7:])
			claims, err := h.service.ParseAccessToken(tokenStr)
			if err != nil {
				return err
			}
			userID, err := uuid.Parse(claims.Subject)
			if err != nil {
				return platform.Unauthorized("invalid-subject", "Token 使用者識別碼無效")
			}
			c.Set(contextUserIDKey, userID)
			c.Set(contextRoleKey, claims.Role)
			c.Set(contextEmailKey, claims.Email)
			return next(c)
		}
	}
}

// RequireAdmin ensures the authenticated user carries the admin role (403 otherwise).
func (h *Handler) RequireAdmin() echo.MiddlewareFunc {
	requireAuth := h.RequireAuth()
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return requireAuth(func(c echo.Context) error {
			role, _ := c.Get(contextRoleKey).(string)
			if role != RoleAdmin {
				return platform.Forbidden("admin-required", "需要管理員權限才能存取此端點")
			}
			return next(c)
		})
	}
}

// UserIDFromContext retrieves the authenticated user UUID from Echo context.
func UserIDFromContext(c echo.Context) (uuid.UUID, bool) {
	id, ok := c.Get(contextUserIDKey).(uuid.UUID)
	return id, ok
}
