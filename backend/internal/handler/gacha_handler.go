package handler

import (
	"net/http"

	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"

	"github.com/gin-gonic/gin"
)

// GachaHandler 每日抽卡（用户侧）
type GachaHandler struct {
	gachaService *service.GachaService
}

func NewGachaHandler(gachaService *service.GachaService) *GachaHandler {
	return &GachaHandler{gachaService: gachaService}
}

type gachaDrawRequest struct {
	Mode string `json:"mode" binding:"required,oneof=free single ten"`
}

// Status GET /api/v1/gacha/status
func (h *GachaHandler) Status(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok {
		response.Unauthorized(c, "User not authenticated")
		return
	}
	status, err := h.gachaService.Status(c.Request.Context(), subject.UserID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, status)
}

// ShareStatus POST /api/v1/gacha/share-check (read-only, authenticated).
func (h *GachaHandler) ShareStatus(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok {
		response.Unauthorized(c, "User not authenticated")
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 1024)
	var req struct {
		Compact     bool    `json:"compact"`
		PreviewCode string  `json:"preview_code" binding:"max=128"`
		Batch       string  `json:"batch_id" binding:"max=40"`
		IDs         []int64 `json:"draw_ids" binding:"max=10,dive,gt=0"`
	}
	if c.ShouldBindJSON(&req) != nil || (len(req.IDs) == 0) != (req.Batch == "") ||
		(len(req.IDs) != 0 && len(req.IDs) != 1 && len(req.IDs) != 10) {
		response.BadRequest(c, "Invalid draw batch")
		return
	}
	if req.Compact {
		activity, err := h.gachaService.Activity(c.Request.Context(), subject.UserID, req.Batch, req.IDs, req.PreviewCode)
		if err != nil {
			response.ErrorFrom(c, err)
			return
		}
		response.Success(c, activity)
		return
	}
	// Preserve the original full response for clients without compact support.
	status, err := h.gachaService.ShareStatus(c.Request.Context(), subject.UserID, req.Batch, req.IDs)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, status)
}

// RecentWins GET /api/v1/gacha/recent-wins
func (h *GachaHandler) RecentWins(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	if _, ok := middleware2.GetAuthSubjectFromContext(c); !ok {
		response.Unauthorized(c, "User not authenticated")
		return
	}
	wins, err := h.gachaService.RecentWins(c.Request.Context())
	if err != nil {
		response.Success(c, []service.GachaWin{})
		return
	}
	response.Success(c, wins)
}

// Draw POST /api/v1/gacha/draw
func (h *GachaHandler) Draw(c *gin.Context) {
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok {
		response.Unauthorized(c, "User not authenticated")
		return
	}
	var req gachaDrawRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}
	result, err := h.gachaService.Draw(c.Request.Context(), subject.UserID, req.Mode)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, result)
}

// History GET /api/v1/gacha/history
func (h *GachaHandler) History(c *gin.Context) {
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok {
		response.Unauthorized(c, "User not authenticated")
		return
	}
	page, pageSize := service.NormalizeGachaPage(response.ParsePagination(c))
	items, total, err := h.gachaService.History(c.Request.Context(), subject.UserID, page, pageSize)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Paginated(c, items, total, page, pageSize)
}

// Collection GET /api/v1/gacha/collection
func (h *GachaHandler) Collection(c *gin.Context) {
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok {
		response.Unauthorized(c, "User not authenticated")
		return
	}
	items, err := h.gachaService.Collection(c.Request.Context(), subject.UserID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, items)
}

// Tickets GET /api/v1/gacha/tickets
func (h *GachaHandler) Tickets(c *gin.Context) {
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok {
		response.Unauthorized(c, "User not authenticated")
		return
	}
	page, pageSize := service.NormalizeGachaPage(response.ParsePagination(c))
	items, total, err := h.gachaService.Tickets(c.Request.Context(), subject.UserID, page, pageSize)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Paginated(c, items, total, page, pageSize)
}

// Invites GET /api/v1/gacha/invites
func (h *GachaHandler) Invites(c *gin.Context) {
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok {
		response.Unauthorized(c, "User not authenticated")
		return
	}
	page, pageSize := service.NormalizeGachaPage(response.ParsePagination(c))
	items, total, summary, err := h.gachaService.Invites(c.Request.Context(), subject.UserID, page, pageSize)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	pages := 1
	if pageSize > 0 && total > int64(pageSize) {
		pages = int((total + int64(pageSize) - 1) / int64(pageSize))
	}
	response.Success(c, gin.H{
		"items":     items,
		"total":     total,
		"page":      page,
		"page_size": pageSize,
		"pages":     pages,
		"summary":   summary,
	})
}

// DismissIntro POST /api/v1/gacha/intro/dismiss
func (h *GachaHandler) DismissIntro(c *gin.Context) {
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok {
		response.Unauthorized(c, "User not authenticated")
		return
	}
	if err := h.gachaService.DismissIntro(c.Request.Context(), subject.UserID); err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, gin.H{"dismissed": true})
}
