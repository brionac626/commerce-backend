package media

import (
	"net/http"
	"strings"

	"github.com/labstack/echo/v4"

	"github.com/brionac626/commerce-backend/internal/platform"
	"github.com/brionac626/commerce-backend/internal/ports"
)

const maxUploadBytes int64 = 10 * 1024 * 1024 // 10 MiB per OpenAPI spec

var allowedContentTypes = map[string]bool{
	"image/jpeg": true,
	"image/png":  true,
	"image/webp": true,
}

// PresignRequest matches OpenAPI PresignUploadRequest.
type PresignRequest struct {
	Filename    string `json:"filename"`
	ContentType string `json:"contentType"`
	ByteSize    int64  `json:"byteSize"`
}

// PresignResponse matches OpenAPI PresignUploadResponse.
type PresignResponse struct {
	UploadURL        string `json:"uploadUrl"`
	ObjectKey        string `json:"objectKey"`
	PublicURL        string `json:"publicUrl"`
	ExpiresInSeconds int    `json:"expiresInSeconds"`
}

// Handler binds admin media presign routes on Echo v4.
type Handler struct {
	storage ports.StorageProvider
}

func NewHandler(storage ports.StorageProvider) *Handler {
	return &Handler{storage: storage}
}

func (h *Handler) RegisterAdminRoutes(adminGroup *echo.Group) {
	adminGroup.POST("/media/presign", h.presignUpload)
}

func (h *Handler) presignUpload(c echo.Context) error {
	var req PresignRequest
	if err := c.Bind(&req); err != nil {
		return platform.ValidationError("請求 JSON 格式不正確")
	}
	req.Filename = strings.TrimSpace(req.Filename)
	req.ContentType = strings.TrimSpace(strings.ToLower(req.ContentType))

	if req.Filename == "" {
		return platform.ValidationError("filename 為必填欄位")
	}
	if !allowedContentTypes[req.ContentType] {
		return platform.ValidationError("contentType 僅支援 image/jpeg、image/png、image/webp")
	}
	if req.ByteSize < 1 || req.ByteSize > maxUploadBytes {
		return platform.ValidationError("byteSize 必須介於 1 與 10485760 bytes 之間")
	}

	out, err := h.storage.PresignPut(c.Request().Context(), ports.PresignUploadInput{
		Filename:    req.Filename,
		ContentType: req.ContentType,
		ByteSize:    req.ByteSize,
	})
	if err != nil {
		return err
	}

	return c.JSON(http.StatusOK, PresignResponse{
		UploadURL:        out.UploadURL,
		ObjectKey:        out.ObjectKey,
		PublicURL:        out.PublicURL,
		ExpiresInSeconds: out.ExpiresInSeconds,
	})
}
