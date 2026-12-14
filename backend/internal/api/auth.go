package api

import (
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"time"

	"ziyuan-backend/internal/auth"
	"ziyuan-backend/internal/model"
	"ziyuan-backend/internal/storage"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

var validUsernameRegex = regexp.MustCompile(`^[a-zA-Z0-9_\p{Han}-]{2,30}$`)

// IsValidUsername checks whether a username adheres to safe character boundaries (alphanumeric, Han characters, underscore, hyphen, 2-30 chars).
func IsValidUsername(username string) bool {
	return validUsernameRegex.MatchString(username)
}

type AuthHandler struct {
	db *storage.DB
}

func NewAuthHandler(db *storage.DB) *AuthHandler {
	return &AuthHandler{db: db}
}

type RegisterReq struct {
	Username string `json:"username" binding:"required"`
	Password string `json:"password" binding:"required"`
}

type LoginReq struct {
	Username    string `json:"username" binding:"required"`
	Password    string `json:"password" binding:"required"`
	CaptchaID   string `json:"captchaId" binding:"required"`
	CaptchaCode string `json:"captchaCode" binding:"required"`
}

type ChangePasswordReq struct {
	OldPassword string `json:"oldPassword" binding:"required"`
	NewPassword string `json:"newPassword" binding:"required"`
}

// Captcha generates a randomized visual captcha
func (h *AuthHandler) Captcha(c *gin.Context) {
	id, dataURL := auth.DefaultCaptchaStore.Generate()
	c.JSON(http.StatusOK, gin.H{
		"code":    200,
		"message": "success",
		"data": gin.H{
			"captchaId":  id,
			"captchaSvg": dataURL,
		},
	})
}

// Register creates a new user account
func (h *AuthHandler) Register(c *gin.Context) {
	var req RegisterReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"code": 400, "message": "请输入有效的用户名和密码"})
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

	settings, err := h.db.GetSettings()
	if err != nil {
		internalError(c, "读取系统设置", err)
		return
	}
	userCount, _ := h.db.CountUsers()

	// If registration is closed and not the first user
	if !settings.AllowRegistration && userCount > 0 {
		c.JSON(http.StatusForbidden, gin.H{"code": 403, "message": "系统当前已关闭自助注册功能，请联系管理员分配账户"})
		return
	}

	// Check if username already exists
	if existing, _ := h.db.GetUserByUsername(req.Username); existing != nil {
		c.JSON(http.StatusBadRequest, gin.H{"code": 400, "message": "该用户名已被注册，请更换其他名称"})
		return
	}

	hash, err := auth.HashPassword(req.Password)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"code": 500, "message": "密码加密处理异常"})
		return
	}

	newUser := &model.User{
		ID:           uuid.New().String(),
		Username:     req.Username,
		PasswordHash: hash,
		Role:         model.RoleUser,
		Status:       1,
	}

	// The very first account becomes the administrator. The promotion is decided and
	// written inside one transaction, because a CountUsers-then-CreateUser pair let two
	// concurrent registrations both observe zero users and both end up as admins.
	isFirstUser, err := h.db.CreateFirstUserIfEmpty(newUser)
	if err != nil {
		internalError(c, "创建用户", err)
		return
	}
	if !isFirstUser {
		newUser.Role = model.RoleUser
		if err := h.db.CreateUser(newUser); err != nil {
			internalError(c, "创建用户", err)
			return
		}
	}

	// Generate 7-day token. The account already exists at this point, so a signing
	// failure must be reported instead of returning an empty token.
	token, err := auth.GenerateToken(newUser, settings.JWTSecret, 7*24*time.Hour)
	if err != nil {
		slog.Error("registration succeeded but signing credentials failed", "method", c.Request.Method, "path", c.Request.URL.Path, "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"code": 500, "message": "账号已创建成功，但自动登录失败，请返回登录页手动登录"})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"code":    200,
		"message": "注册成功并已自动登录",
		"data": gin.H{
			"token": token,
			"user":  newUser,
		},
	})
}

// Login authenticates existing user credentials
func (h *AuthHandler) Login(c *gin.Context) {
	var req LoginReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"code": 400, "message": "请输入用户名、密码及验证码"})
		return
	}

	req.Username = strings.TrimSpace(req.Username)
	req.Password = strings.TrimSpace(req.Password)
	req.CaptchaID = strings.TrimSpace(req.CaptchaID)
	req.CaptchaCode = strings.TrimSpace(req.CaptchaCode)

	if !auth.DefaultCaptchaStore.Verify(req.CaptchaID, req.CaptchaCode) {
		c.JSON(http.StatusBadRequest, gin.H{"code": 400, "message": "验证码不正确或已过期，请刷新重试"})
		return
	}

	if len(req.Password) > 72 {
		c.JSON(http.StatusUnauthorized, gin.H{"code": 401, "message": "用户名或密码错误"})
		return
	}

	user, err := h.db.GetUserByUsername(req.Username)
	if err != nil || user == nil {
		c.JSON(http.StatusUnauthorized, gin.H{"code": 401, "message": "用户名或密码错误"})
		return
	}

	if !auth.CheckPassword(user.PasswordHash, req.Password) {
		c.JSON(http.StatusUnauthorized, gin.H{"code": 401, "message": "用户名或密码错误"})
		return
	}

	if user.Status == 0 {
		c.JSON(http.StatusForbidden, gin.H{"code": 403, "message": "该账户已被管理员禁用，请联系管理员"})
		return
	}

	settings, err := h.db.GetSettings()
	if err != nil {
		internalError(c, "读取系统设置", err)
		return
	}
	token, err := auth.GenerateToken(user, settings.JWTSecret, 7*24*time.Hour)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"code": 500, "message": "生成鉴权凭据失败"})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"code":    200,
		"message": "登录成功",
		"data": gin.H{
			"token": token,
			"user":  user,
		},
	})
}

// GetCurrentUser returns the profile of currently logged-in user
func (h *AuthHandler) GetCurrentUser(c *gin.Context) {
	user := auth.GetCurrentUser(c)
	if user == nil {
		c.JSON(http.StatusUnauthorized, gin.H{"code": 401, "message": "未登录"})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"code":    200,
		"message": "success",
		"data":    user,
	})
}

// ChangePassword allows logged-in user to change their password
func (h *AuthHandler) ChangePassword(c *gin.Context) {
	user := auth.GetCurrentUser(c)
	if user == nil {
		c.JSON(http.StatusUnauthorized, gin.H{"code": 401, "message": "未登录"})
		return
	}

	var req ChangePasswordReq
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"code": 400, "message": "请输入旧密码和新密码"})
		return
	}

	req.OldPassword = strings.TrimSpace(req.OldPassword)
	req.NewPassword = strings.TrimSpace(req.NewPassword)

	if !auth.CheckPassword(user.PasswordHash, req.OldPassword) {
		c.JSON(http.StatusBadRequest, gin.H{"code": 400, "message": "原密码不正确"})
		return
	}

	if len(req.NewPassword) < 6 || len(req.NewPassword) > 72 {
		c.JSON(http.StatusBadRequest, gin.H{"code": 400, "message": "新密码长度需在 6 到 72 个字符之间"})
		return
	}

	if req.NewPassword == req.OldPassword {
		c.JSON(http.StatusBadRequest, gin.H{"code": 400, "message": "新密码不能与原密码相同"})
		return
	}

	newHash, err := auth.HashPassword(req.NewPassword)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"code": 500, "message": "密码加密异常"})
		return
	}

	if err := h.db.UpdateUserPassword(user.ID, newHash); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"code": 500, "message": "更新密码失败"})
		return
	}

	// Invalidate caches and terminate existing SSE connections; the token version bump
	// also rejects those old tokens on their next API request.
	auth.DisconnectUserSessions(user.ID)

	// The new token must carry the bumped token version, otherwise it would be rejected
	// by RequireAuth on the very next request. Work on a copy so the user object that may
	// still be shared through the auth cache is never mutated concurrently.
	updatedUser := *user
	updatedUser.PasswordHash = newHash
	updatedUser.TokenVersion++

	// Issue a refreshed 7-day token for seamless ongoing authentication. The password is
	// already changed and the token version bumped, so a failure here means the client has
	// to log in again rather than silently keeping a stale, now-invalid token.
	settings, tokenErr := h.db.GetSettings()
	if tokenErr == nil {
		newToken, genErr := auth.GenerateToken(&updatedUser, settings.JWTSecret, 7*24*time.Hour)
		if genErr == nil {
			c.JSON(http.StatusOK, gin.H{
				"code":    200,
				"message": "密码修改成功，请妥善保管",
				"data": gin.H{
					"token": newToken,
				},
			})
			return
		}
		tokenErr = genErr
	}
	slog.Error("password changed but signing new credentials failed", "method", c.Request.Method, "path", c.Request.URL.Path, "error", tokenErr)
	c.JSON(http.StatusInternalServerError, gin.H{"code": 500, "message": "密码已修改，但新登录凭据签发失败，请重新登录"})
}
