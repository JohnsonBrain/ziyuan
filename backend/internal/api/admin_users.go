package api

import (
	"database/sql"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"ziyuan-backend/internal/auth"
	"ziyuan-backend/internal/model"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

// GetUsers preserves the original array response for clients without pagination.
func (h *AdminHandler) GetUsers(c *gin.Context) {
	params := c.Request.URL.Query()
	var data any
	var err error
	if params.Has("page") || params.Has("pageSize") || params.Has("role") || params.Has("q") {
		page, pageErr := strconv.Atoi(c.DefaultQuery("page", "1"))
		size, sizeErr := strconv.Atoi(c.DefaultQuery("pageSize", "10"))
		role := c.DefaultQuery("role", "all")
		if pageErr != nil || page < 1 || sizeErr != nil || size < 1 || size > 100 || (role != "all" && role != "admin" && role != "user") {
			c.JSON(http.StatusBadRequest, gin.H{"code": 400, "message": "页码须为正整数，每页 1 至 100 人，角色须为 all、admin 或 user"})
			return
		}
		data, err = h.db.ListUsersPage(c.Request.Context(), page, size, role, c.Query("q"))
	} else {
		data, err = h.db.GetAllUsers()
	}
	if err != nil {
		internalError(c, "获取用户列表", err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"code": 200, "message": "success", "data": data})
}

type AdminCreateUserReq struct {
	Username string         `json:"username" binding:"required"`
	Password string         `json:"password" binding:"required"`
	Role     model.UserRole `json:"role"`
}

// CreateUser allows administrator to provision new accounts directly
func (h *AdminHandler) CreateUser(c *gin.Context) {
	var req AdminCreateUserReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"code": 400, "message": "无效的用户创建参数"})
		return
	}

	req.Username = strings.TrimSpace(req.Username)
	req.Password = strings.TrimSpace(req.Password)

	if !IsValidUsername(req.Username) {
		c.JSON(http.StatusBadRequest, gin.H{"code": 400, "message": "用户名仅支持 2 到 30 位的中文、字母、数字、下划线及减号"})
		return
	}
	if len(req.Password) < 6 || len(req.Password) > 72 {
		c.JSON(http.StatusBadRequest, gin.H{"code": 400, "message": "密码长度需在 6 到 72 个字符之间"})
		return
	}

	existing, err := h.db.GetUserByUsername(req.Username)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		internalError(c, "查询用户名", err)
		return
	}
	if existing != nil {
		c.JSON(http.StatusBadRequest, gin.H{"code": 400, "message": "该用户名已存在"})
		return
	}

	hash, err := auth.HashPassword(req.Password)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"code": 500, "message": "密码哈希失败"})
		return
	}

	role := req.Role
	if role != model.RoleAdmin && role != model.RoleUser {
		role = model.RoleUser
	}

	newUser := &model.User{
		ID:           uuid.New().String(),
		Username:     req.Username,
		PasswordHash: hash,
		Role:         role,
		Status:       1,
	}

	if err := h.db.CreateUser(newUser); err != nil {
		internalError(c, "创建用户", err)
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"code":    200,
		"message": "用户创建成功",
		"data":    newUser,
	})
}

type UpdateStatusReq struct {
	Status *int `json:"status"` // 1: enabled, 0: disabled
}

// requireTargetUser resolves the :id route parameter to an existing account. Without
// this guard every mutation below reported success for IDs that do not exist, so the
// admin UI claimed "已更新/已删除" while nothing changed.
func (h *AdminHandler) requireTargetUser(c *gin.Context, targetID string) *model.User {
	user, err := h.db.GetUserByID(targetID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		internalError(c, "查询用户", err)
		return nil
	}
	if user == nil {
		c.JSON(http.StatusNotFound, gin.H{"code": 404, "message": "用户不存在"})
		return nil
	}
	return user
}

// UpdateUserStatus toggles user enable/disable state
func (h *AdminHandler) UpdateUserStatus(c *gin.Context) {
	targetID := c.Param("id")
	if h.requireTargetUser(c, targetID) == nil {
		return
	}
	currentUser := auth.GetCurrentUser(c)
	if currentUser != nil && currentUser.ID == targetID {
		c.JSON(http.StatusBadRequest, gin.H{"code": 400, "message": "禁止停用自己的管理员账号"})
		return
	}

	var req UpdateStatusReq
	if err := c.ShouldBindJSON(&req); err != nil || req.Status == nil || (*req.Status != 0 && *req.Status != 1) {
		c.JSON(http.StatusBadRequest, gin.H{"code": 400, "message": "账号状态必须为 0 或 1"})
		return
	}

	newStatus := *req.Status
	if err := h.db.UpdateUserStatus(targetID, newStatus); err != nil {
		internalError(c, "更新用户状态", err)
		return
	}

	auth.InvalidateUserCache(targetID)
	if newStatus == 0 {
		auth.DisconnectUserSessions(targetID)
	}

	c.JSON(http.StatusOK, gin.H{
		"code":    200,
		"message": "用户状态已更新",
		"data":    gin.H{"id": targetID, "status": newStatus},
	})
}

type UpdateRoleReq struct {
	Role model.UserRole `json:"role" binding:"required"`
}

// UpdateUserRole updates target user role
func (h *AdminHandler) UpdateUserRole(c *gin.Context) {
	targetID := c.Param("id")
	if h.requireTargetUser(c, targetID) == nil {
		return
	}
	currentUser := auth.GetCurrentUser(c)
	if currentUser != nil && currentUser.ID == targetID {
		c.JSON(http.StatusBadRequest, gin.H{"code": 400, "message": "禁止更改自己的管理权限"})
		return
	}

	var req UpdateRoleReq
	if err := c.ShouldBindJSON(&req); err != nil || (req.Role != model.RoleAdmin && req.Role != model.RoleUser) {
		c.JSON(http.StatusBadRequest, gin.H{"code": 400, "message": "无效的角色参数"})
		return
	}

	if err := h.db.UpdateUserRole(targetID, req.Role); err != nil {
		internalError(c, "更新角色", err)
		return
	}

	auth.InvalidateUserCache(targetID)
	auth.DisconnectUserSessions(targetID)

	c.JSON(http.StatusOK, gin.H{
		"code":    200,
		"message": "用户角色已更新",
		"data":    gin.H{"id": targetID, "role": req.Role},
	})
}

type ResetPasswordReq struct {
	NewPassword string `json:"newPassword" binding:"required"`
}

// ResetUserPassword allows administrator to reset any user password
func (h *AdminHandler) ResetUserPassword(c *gin.Context) {
	targetID := c.Param("id")
	if h.requireTargetUser(c, targetID) == nil {
		return
	}
	var req ResetPasswordReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"code": 400, "message": "无效的重置密码参数"})
		return
	}

	pwd := strings.TrimSpace(req.NewPassword)
	if len(pwd) < 6 || len(pwd) > 72 {
		c.JSON(http.StatusBadRequest, gin.H{"code": 400, "message": "重置密码长度需在 6 到 72 个字符之间"})
		return
	}

	newHash, err := auth.HashPassword(pwd)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"code": 500, "message": "加密处理失败"})
		return
	}

	if err := h.db.UpdateUserPassword(targetID, newHash); err != nil {
		internalError(c, "重置密码", err)
		return
	}

	auth.InvalidateUserCache(targetID)
	auth.DisconnectUserSessions(targetID)

	c.JSON(http.StatusOK, gin.H{
		"code":    200,
		"message": "密码重置成功",
	})
}

// DeleteUser deletes user account and cancels/cleans up any active tasks
func (h *AdminHandler) DeleteUser(c *gin.Context) {
	targetID := c.Param("id")
	if h.requireTargetUser(c, targetID) == nil {
		return
	}
	currentUser := auth.GetCurrentUser(c)
	if currentUser != nil && currentUser.ID == targetID {
		c.JSON(http.StatusBadRequest, gin.H{"code": 400, "message": "禁止删除自己的账号"})
		return
	}

	// 1. Terminate and cleanup any active download tasks belonging to this user
	if h.manager != nil {
		if err := h.manager.CleanupUserTasks(targetID, false); err != nil {
			internalError(c, "清理用户下载任务", err)
			return
		}
	}

	// 2. Delete user account from database
	if err := h.db.DeleteUser(targetID); err != nil {
		internalError(c, "删除用户", err)
		return
	}

	auth.InvalidateUserCache(targetID)
	auth.DisconnectUserSessions(targetID)

	c.JSON(http.StatusOK, gin.H{
		"code":    200,
		"message": "用户及其任务调度已清除",
	})
}
