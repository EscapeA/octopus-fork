package handlers

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/lingyuins/octopus/internal/model"
	"github.com/lingyuins/octopus/internal/op/calllimit"
	"github.com/lingyuins/octopus/internal/server/auth"
	"github.com/lingyuins/octopus/internal/server/middleware"
	"github.com/lingyuins/octopus/internal/server/resp"
	"github.com/lingyuins/octopus/internal/server/router"
)

func init() {
	router.NewGroupRouter("/api/v1/call-limit").
		Use(middleware.Auth()).
		Use(middleware.RequirePermission(auth.PermGroupsRead)).
		Use(middleware.RequireJSON()).
		AddRoute(
			router.NewRoute("/list", http.MethodGet).
				Handle(listCallLimits),
		).
		AddRoute(
			router.NewRoute("/upsert", http.MethodPost).
				Use(middleware.RequirePermission(auth.PermGroupsWrite)).
				Handle(upsertCallLimit),
		).
		AddRoute(
			router.NewRoute("/delete", http.MethodPost).
				Use(middleware.RequirePermission(auth.PermGroupsWrite)).
				Handle(deleteCallLimit),
		).
		AddRoute(
			router.NewRoute("/reset", http.MethodPost).
				Use(middleware.RequirePermission(auth.PermGroupsWrite)).
				Handle(resetCallLimit),
		)
}

// listCallLimits 返回全部限额配置 + 当前窗口已用次数 / 剩余 / 下次重置时间。
func listCallLimits(c *gin.Context) {
	views, err := calllimit.List(c.Request.Context())
	if err != nil {
		resp.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	if views == nil {
		views = []model.ModelCallLimitView{}
	}
	resp.Success(c, views)
}

// upsertCallLimit 创建或更新一行限额（按 scope+group+channel+model 唯一键）。
func upsertCallLimit(c *gin.Context) {
	var req model.ModelCallLimitUpsertRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		resp.Error(c, http.StatusBadRequest, err.Error())
		return
	}
	limit, err := calllimit.Upsert(c.Request.Context(), req)
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, calllimit.ErrInvalidLimit) {
			status = http.StatusBadRequest
		}
		resp.Error(c, status, err.Error())
		return
	}
	resp.Success(c, limit)
}

// deleteCallLimit 删除一行限额（不自动恢复被它禁用的分组项，由用户决定）。
func deleteCallLimit(c *gin.Context) {
	var req struct {
		ID int `json:"id" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		resp.Error(c, http.StatusBadRequest, err.Error())
		return
	}
	if err := calllimit.Delete(c.Request.Context(), req.ID); err != nil {
		resp.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	resp.Success(c, nil)
}

// resetCallLimit 手动清零当前窗口计数。
func resetCallLimit(c *gin.Context) {
	var req struct {
		ID int `json:"id" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		resp.Error(c, http.StatusBadRequest, err.Error())
		return
	}
	if err := calllimit.Reset(c.Request.Context(), req.ID); err != nil {
		resp.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	resp.Success(c, nil)
}

