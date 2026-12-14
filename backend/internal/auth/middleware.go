package auth

import (
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"ziyuan-backend/internal/model"
	"ziyuan-backend/internal/storage"

	"github.com/gin-gonic/gin"
)

const ContextUserKey = "auth_user"

type cachedUserEntry struct {
	user      *model.User
	expiresAt time.Time
}

var (
	userCache           = make(map[string]cachedUserEntry)
	userCacheMu         sync.RWMutex
	userDisconnectChans = make(map[string][]chan struct{})
	userDisconnectMu    sync.Mutex
)

// InvalidateUserCache clears the memory cache for a given user ID or all users when empty
func InvalidateUserCache(userID ...string) {
	userCacheMu.Lock()
	defer userCacheMu.Unlock()
	if len(userID) > 0 && userID[0] != "" {
		delete(userCache, userID[0])
	} else {
		userCache = make(map[string]cachedUserEntry)
	}
}

// RegisterUserSession registers an SSE or long-lived connection for a given user.
// It returns a read-only channel that is closed when the user is disconnected,
// along with an unregister cleanup function.
func RegisterUserSession(userID string) (<-chan struct{}, func()) {
	userDisconnectMu.Lock()
	defer userDisconnectMu.Unlock()

	ch := make(chan struct{})
	userDisconnectChans[userID] = append(userDisconnectChans[userID], ch)

	cleanup := func() {
		userDisconnectMu.Lock()
		defer userDisconnectMu.Unlock()
		list := userDisconnectChans[userID]
		for i, c := range list {
			if c == ch {
				userDisconnectChans[userID] = append(list[:i], list[i+1:]...)
				break
			}
		}
		if len(userDisconnectChans[userID]) == 0 {
			delete(userDisconnectChans, userID)
		}
	}

	return ch, cleanup
}

// DisconnectUserSessions invalidates the user's cache and abruptly terminates all active SSE/long-lived connections.
func DisconnectUserSessions(userID string) {
	InvalidateUserCache(userID)

	userDisconnectMu.Lock()
	chans := userDisconnectChans[userID]
	delete(userDisconnectChans, userID)
	userDisconnectMu.Unlock()

	for _, ch := range chans {
		close(ch)
	}
}

// GetCachedUser retrieves a user by ID with a 30-second memory cache to eliminate SQLite lock contention
func GetCachedUser(db *storage.DB, userID string) (*model.User, error) {
	now := time.Now()
	userCacheMu.RLock()
	entry, found := userCache[userID]
	if found && now.Before(entry.expiresAt) {
		userCacheMu.RUnlock()
		return entry.user, nil
	}
	userCacheMu.RUnlock()

	user, err := db.GetUserByID(userID)
	if err != nil || user == nil {
		return nil, err
	}

	userCacheMu.Lock()
	userCache[userID] = cachedUserEntry{
		user:      user,
		expiresAt: now.Add(30 * time.Second),
	}
	userCacheMu.Unlock()
	return user, nil
}

// RequireAuth ensures a valid JWT token is provided.
// If requiredRole is specified (e.g. RoleAdmin), user must possess that role.
func RequireAuth(db *storage.DB, requiredRole model.UserRole) gin.HandlerFunc {
	return func(c *gin.Context) {
		token := extractToken(c)
		if token == "" {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{
				"code":    401,
				"message": "请先登录",
			})
			return
		}

		settings, err := db.GetSettings()
		if err != nil {
			c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"code": 503, "message": "暂时无法验证登录状态"})
			return
		}
		secret := ResolveSecret(settings.JWTSecret)

		claims, err := ParseToken(token, secret)
		if err != nil {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{
				"code":    401,
				"message": "登录凭据已失效，请重新登录",
			})
			return
		}

		// Verify user status via cached DB access to reduce SQLite lock contention
		user, err := GetCachedUser(db, claims.UserID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"code": 503, "message": "暂时无法验证登录状态"})
			return
		}
		if err != nil || user == nil {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{
				"code":    401,
				"message": "用户不存在或已被删除",
			})
			return
		}

		if user.Status == 0 {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{
				"code":    403,
				"message": "您的账户已被禁用，请联系管理员",
			})
			return
		}

		if claims.Ver != user.TokenVersion {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{
				"code":    401,
				"message": "登录凭据已失效，请重新登录",
			})
			return
		}

		if requiredRole != "" && user.Role != requiredRole && user.Role != model.RoleAdmin {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{
				"code":    403,
				"message": "权限不足，需要管理员权限",
			})
			return
		}

		// Sliding window token auto-refresh: if remaining lifetime is under 24 hours, issue a refreshed token
		if claims.Exp > 0 && time.Until(time.Unix(claims.Exp, 0)) < 24*time.Hour {
			if refreshedToken, err := GenerateToken(user, secret, 7*24*time.Hour); err == nil {
				c.Header("X-Refresh-Token", refreshedToken)
				c.Header("Access-Control-Expose-Headers", "X-Refresh-Token, Content-Disposition, Content-Length")
			}
		}

		c.Set(ContextUserKey, user)
		c.Next()
	}
}

// OptionalAuth attaches user to context if valid token provided, but does not block requests
func OptionalAuth(db *storage.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		token := extractToken(c)
		if token != "" {
			settings, _ := db.GetSettings()
			secret := ResolveSecret(settings.JWTSecret)
			if claims, err := ParseToken(token, secret); err == nil {
				if user, err := GetCachedUser(db, claims.UserID); err == nil && user != nil && user.Status == 1 && claims.Ver == user.TokenVersion {
					c.Set(ContextUserKey, user)
					if claims.Exp > 0 && time.Until(time.Unix(claims.Exp, 0)) < 24*time.Hour {
						if refreshedToken, err := GenerateToken(user, secret, 7*24*time.Hour); err == nil {
							c.Header("X-Refresh-Token", refreshedToken)
							c.Header("Access-Control-Expose-Headers", "X-Refresh-Token, Content-Disposition, Content-Length")
						}
					}
				}
			}
		}
		c.Next()
	}
}

// GetCurrentUser extracts current user from gin Context
func GetCurrentUser(c *gin.Context) *model.User {
	val, exists := c.Get(ContextUserKey)
	if !exists {
		return nil
	}
	user, ok := val.(*model.User)
	if !ok {
		return nil
	}
	return user
}

func extractToken(c *gin.Context) string {
	authHeader := c.GetHeader("Authorization")
	if authHeader != "" {
		parts := strings.SplitN(authHeader, " ", 2)
		if len(parts) == 2 && strings.EqualFold(parts[0], "Bearer") {
			return strings.TrimSpace(parts[1])
		}
		return strings.TrimSpace(authHeader)
	}
	// No ?token= fallback: a session JWT in the URL leaks into proxy logs, browser
	// history and Referer headers. Media playback and the SSE stream authenticate with
	// their own short-lived tokens instead.
	return ""
}
