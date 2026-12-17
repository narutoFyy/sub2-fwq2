package admin

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"

	"github.com/gin-gonic/gin"
)

// GachaHandler 抽卡管理（后台）
type GachaHandler struct {
	gachaService *service.GachaService
}

func NewGachaHandler(gachaService *service.GachaService) *GachaHandler {
	return &GachaHandler{gachaService: gachaService}
}

func gachaOperatorID(c *gin.Context) int64 {
	if subject, ok := middleware.GetAuthSubjectFromContext(c); ok {
		return subject.UserID
	}
	return 0
}

func parseGachaFilter(c *gin.Context) service.GachaAdminFilter {
	page, pageSize := service.NormalizeGachaPage(response.ParsePagination(c))
	f := service.GachaAdminFilter{
		Source:   strings.TrimSpace(c.Query("source")),
		Pool:     strings.TrimSpace(c.Query("pool")),
		Rarity:   strings.ToUpper(strings.TrimSpace(c.Query("rarity"))),
		Status:   strings.TrimSpace(c.Query("status")),
		Page:     page,
		PageSize: pageSize,
	}
	if v, err := strconv.ParseInt(strings.TrimSpace(c.Query("user_id")), 10, 64); err == nil && v > 0 {
		f.UserID = v
	}
	return f
}

// Overview GET /api/v1/admin/gacha/overview
func (h *GachaHandler) Overview(c *gin.Context) {
	ov, err := h.gachaService.AdminOverview(c.Request.Context())
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, ov)
}

// GetConfig GET /api/v1/admin/gacha/config
func (h *GachaHandler) GetConfig(c *gin.Context) {
	response.Success(c, h.gachaService.Config(c.Request.Context()))
}

// PUT 是全量替换。先区分缺省、null 和合法的 0，再按具体类型解码并校验业务范围。
type gachaConfigRequest service.GachaConfig

func (cfg *gachaConfigRequest) UnmarshalJSON(data []byte) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	required := func(row map[string]json.RawMessage, keys ...string) error {
		for _, key := range keys {
			if len(row[key]) == 0 || string(row[key]) == "null" {
				return fmt.Errorf("missing required field %s", key)
			}
		}
		return nil
	}
	if err := required(fields, "enabled", "free_min_recharge_30d", "free_daily_budget", "pity_threshold", "ticket_validity_days",
		"tickets_per_topup_cap", "tickets_per_user_month_cap", "invite_ticket_enabled", "invite_register_tickets", "invite_daily_cap",
		"invite_paid_threshold", "invite_paid_tickets", "ur_monthly_stock", "ur_fallback_amount", "launch_threshold", "launch_tickets",
		"ticket_tiers", "free_pool", "single_pool", "guaranteed_pool"); err != nil {
		return err
	}
	for _, key := range []string{"ticket_tiers", "free_pool", "single_pool", "guaranteed_pool"} {
		var rows []map[string]json.RawMessage
		if err := json.Unmarshal(fields[key], &rows); err != nil {
			return err
		}
		keys := []string{"rarity", "weight", "amount"}
		if key == "ticket_tiers" {
			keys = []string{"min_amount", "tickets"}
		}
		for _, row := range rows {
			if err := required(row, keys...); err != nil {
				return fmt.Errorf("%s: %w", key, err)
			}
		}
	}
	return json.Unmarshal(data, (*service.GachaConfig)(cfg))
}

// UpdateConfig PUT /api/v1/admin/gacha/config
func (h *GachaHandler) UpdateConfig(c *gin.Context) {
	var cfg gachaConfigRequest
	if err := c.ShouldBindJSON(&cfg); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}
	saved, err := h.gachaService.UpdateConfig(c.Request.Context(), service.GachaConfig(cfg))
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, saved)
}

// ListGrants GET /api/v1/admin/gacha/grants
func (h *GachaHandler) ListGrants(c *gin.Context) {
	f := parseGachaFilter(c)
	items, total, err := h.gachaService.AdminListGrants(c.Request.Context(), f)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Paginated(c, items, total, f.Page, f.PageSize)
}

type gachaGrantRequest struct {
	UserIDs  []int64  `json:"user_ids"`
	Emails   []string `json:"emails"`
	Quantity int      `json:"quantity" binding:"required"`
	Reason   string   `json:"reason" binding:"required"`
	// RequestID 前端为同一次发券生成，重试时复用，用来去重
	RequestID string `json:"request_id"`
}

// GrantTickets POST /api/v1/admin/gacha/grants
func (h *GachaHandler) GrantTickets(c *gin.Context) {
	var req gachaGrantRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}
	result, err := h.gachaService.AdminGrantTickets(c.Request.Context(), gachaOperatorID(c), req.UserIDs, req.Emails, req.Quantity, req.Reason, req.RequestID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, result)
}

type gachaNoteRequest struct {
	Reason string `json:"reason"`
	Note   string `json:"note"`
}

// RevokeGrant POST /api/v1/admin/gacha/grants/:id/revoke
func (h *GachaHandler) RevokeGrant(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		response.BadRequest(c, "Invalid grant id")
		return
	}
	var req gachaNoteRequest
	_ = c.ShouldBindJSON(&req)
	grant, err := h.gachaService.AdminRevokeGrant(c.Request.Context(), id, req.Reason)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, grant)
}

// ListDraws GET /api/v1/admin/gacha/draws
func (h *GachaHandler) ListDraws(c *gin.Context) {
	f := parseGachaFilter(c)
	items, total, err := h.gachaService.AdminListDraws(c.Request.Context(), f)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Paginated(c, items, total, f.Page, f.PageSize)
}

// ListURVouchers GET /api/v1/admin/gacha/ur-vouchers
func (h *GachaHandler) ListURVouchers(c *gin.Context) {
	f := parseGachaFilter(c)
	items, total, err := h.gachaService.AdminListURVouchers(c.Request.Context(), f)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Paginated(c, items, total, f.Page, f.PageSize)
}

func (h *GachaHandler) updateVoucher(c *gin.Context, status string) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		response.BadRequest(c, "Invalid voucher id")
		return
	}
	var req gachaNoteRequest
	_ = c.ShouldBindJSON(&req)
	v, err := h.gachaService.AdminUpdateURVoucher(c.Request.Context(), id, status, req.Note, gachaOperatorID(c))
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, v)
}

// DeliverURVoucher POST /api/v1/admin/gacha/ur-vouchers/:id/deliver
func (h *GachaHandler) DeliverURVoucher(c *gin.Context) {
	h.updateVoucher(c, service.GachaVoucherDelivered)
}

// RecoverURVoucher POST /api/v1/admin/gacha/ur-vouchers/:id/recover
func (h *GachaHandler) RecoverURVoucher(c *gin.Context) {
	h.updateVoucher(c, service.GachaVoucherRecovered)
}

// RevokeURVoucher POST /api/v1/admin/gacha/ur-vouchers/:id/revoke
func (h *GachaHandler) RevokeURVoucher(c *gin.Context) {
	h.updateVoucher(c, service.GachaVoucherRevoked)
}

// LaunchCandidates GET /api/v1/admin/gacha/launch-candidates
func (h *GachaHandler) LaunchCandidates(c *gin.Context) {
	items, err := h.gachaService.AdminLaunchCandidates(c.Request.Context())
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, items)
}

type gachaLaunchRequest struct {
	UserIDs []int64 `json:"user_ids" binding:"required"`
}

// GrantLaunch POST /api/v1/admin/gacha/launch-grants
func (h *GachaHandler) GrantLaunch(c *gin.Context) {
	var req gachaLaunchRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}
	result, err := h.gachaService.AdminGrantLaunch(c.Request.Context(), gachaOperatorID(c), req.UserIDs)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, result)
}
