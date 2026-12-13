package handlers

import (
	"net/http"

	"github.com/gin-gonic/gin"
)

// GetAllCurrencyStatus returns currency status for all class ratings across all licenses
func (h *APIHandler) GetAllCurrencyStatus(c *gin.Context) {
	userID, ok := h.requireUserID(c)
	if !ok {
		return
	}

	result, err := h.currencyService.EvaluateAll(c.Request.Context(), userID)
	if err != nil {
		h.sendError(c, http.StatusInternalServerError, "Failed to evaluate currency")
		return
	}

	c.JSON(http.StatusOK, result)
}
