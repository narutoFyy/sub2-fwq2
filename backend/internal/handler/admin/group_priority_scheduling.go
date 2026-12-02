package admin

import (
	"net/http"
	"strconv"

	"github.com/Wei-Shaw/sub2api/internal/pkg/adminaccess"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

func (h *GroupHandler) prioritySchedulingGroupID(c *gin.Context) (int64, bool) {
	ctx := c.Request.Context()
	if adminaccess.RestrictedFromContext(ctx) != nil {
		response.Error(c, http.StatusForbidden, "Full administrator access is required")
		return 0, false
	}
	if h.rejectUnsupportedSimpleModeOperation(c, "advanced") {
		return 0, false
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		response.BadRequest(c, "Invalid group ID")
		return 0, false
	}
	if _, err = h.adminService.GetGroup(ctx, id); err != nil {
		response.ErrorFrom(c, err)
		return 0, false
	}
	return id, true
}

func (h *GroupHandler) GetPriorityScheduling(c *gin.Context) {
	id, ok := h.prioritySchedulingGroupID(c)
	if !ok {
		return
	}
	value, err := h.settingService.GetGroupPriorityScheduling(c.Request.Context(), id)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, value)
}

func (h *GroupHandler) UpdatePriorityScheduling(c *gin.Context) {
	id, ok := h.prioritySchedulingGroupID(c)
	if !ok {
		return
	}
	var update service.GroupPrioritySchedulingUpdate
	if err := c.ShouldBindJSON(&update); err != nil {
		response.BadRequest(c, "Invalid priority scheduling settings")
		return
	}
	value, err := h.settingService.UpdateGroupPriorityScheduling(c.Request.Context(), id, update)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, value)
}
