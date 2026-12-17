package handler

import (
	"encoding/json"
	"io"
	"net/http"

	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

func (h *AuthHandler) SliderChallenge(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	challenge, err := h.authService.NewSliderChallenge(c.Request.Context(), middleware.SecurityClientIP(c))
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, challenge)
}

func (h *AuthHandler) SliderVerify(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 8192)
	// Read through EOF so neither a second value nor long trailing
	// whitespace can evade the limit, including on chunked requests.
	body, err := io.ReadAll(c.Request.Body)
	var attempt *service.SliderAttempt
	if err != nil || json.Unmarshal(body, &attempt) != nil || attempt == nil {
		response.BadRequest(c, "Invalid slider attempt")
		return
	}
	ticket, err := h.authService.VerifySlider(c.Request.Context(), middleware.SecurityClientIP(c), *attempt)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, ticket)
}
