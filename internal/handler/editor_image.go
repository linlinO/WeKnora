package handler

import (
	"io"
	"net/http"

	"github.com/Tencent/WeKnora/internal/errors"
	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/gin-gonic/gin"
)

const maxEditorImageBytes = 10 << 20

// UploadEditorImage accepts one raster image as the request body.
func (h *KnowledgeHandler) UploadEditorImage(c *gin.Context) {
	kb, _, tenantID, _, err := h.validateKnowledgeBaseWriteAccessWithKBID(c, c.Param("id"))
	if err != nil {
		c.Error(err)
		return
	}
	data, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, maxEditorImageBytes))
	if err != nil {
		if _, ok := err.(*http.MaxBytesError); ok {
			c.AbortWithStatus(http.StatusRequestEntityTooLarge)
			return
		}
		c.Error(errors.NewBadRequestError("Failed to read image"))
		return
	}
	ext := map[string]string{"image/png": "png", "image/jpeg": "jpg", "image/gif": "gif", "image/webp": "webp"}[http.DetectContentType(data)]
	if ext == "" {
		c.AbortWithStatus(http.StatusUnsupportedMediaType)
		return
	}
	ctx := types.WithExecutionTenant(c.Request.Context(), tenantID)
	ref, err := h.kgService.SaveEditorImage(ctx, kb, data, "clipboard."+ext)
	if err != nil {
		logger.Error(ctx, "Failed to store clipboard image", err)
		c.Error(errors.NewInternalServerError("Failed to store image"))
		return
	}
	c.JSON(http.StatusCreated, gin.H{"success": true, "data": gin.H{"reference": ref}})
}
