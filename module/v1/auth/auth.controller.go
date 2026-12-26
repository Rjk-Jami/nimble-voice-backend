package auth

import (
	"net/http"
	"strings"

	"nimble-voice-backend/config"
	"nimble-voice-backend/middleware"
	"nimble-voice-backend/utils/httpx"
	"nimble-voice-backend/utils/jwt"

	"github.com/gin-gonic/gin"
)

type AuthController struct {
	service AuthServiceInterface
	isProd  bool
}

func NewAuthController(service AuthServiceInterface, cfgs ...*config.Config) AuthController {
	isProd := false
	if len(cfgs) > 0 && cfgs[0] != nil {
		isProd = strings.EqualFold(cfgs[0].Environment, "production")
	}
	return AuthController{service: service, isProd: isProd}
}

const presenceAuthCookieName = "nimble_presence"

func (c AuthController) refreshCookieName() string {
	if c.isProd {
		return "__Host-nimble_refresh"
	}
	return "nimble_refresh"
}

func setNoStore(ctx *gin.Context) {
	ctx.Header("Cache-Control", "no-store")
	ctx.Header("Pragma", "no-cache")
}

func isSecureRequest(ctx *gin.Context, isProd bool) bool {
	return isProd || ctx.Request.TLS != nil || strings.EqualFold(ctx.GetHeader("X-Forwarded-Proto"), "https")
}

func (c AuthController) setAuthCookies(ctx *gin.Context, response httpx.APIResponse) {
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		return
	}
	authResponse, ok := response.Data.(AuthResponse)
	if !ok {
		return
	}
	secure := isSecureRequest(ctx, c.isProd)
	ctx.SetSameSite(http.SameSiteLaxMode)
	if authResponse.RefreshToken != "" {
		ctx.SetCookie(c.refreshCookieName(), authResponse.RefreshToken, int(SessionAbsoluteTTL.Seconds()), "/", "", secure, true)
	}
	if authResponse.Token != "" {
		presenceSameSite := http.SameSiteLaxMode
		if secure {
			presenceSameSite = http.SameSiteNoneMode
		}
		ctx.SetSameSite(presenceSameSite)
		ctx.SetCookie(presenceAuthCookieName, authResponse.Token, 7*24*60*60, "/ws/presence", "", secure, true)
	}
}

func (c AuthController) clearAuthCookies(ctx *gin.Context) {
	secure := isSecureRequest(ctx, c.isProd)
	ctx.SetSameSite(http.SameSiteLaxMode)
	ctx.SetCookie(c.refreshCookieName(), "", -1, "/", "", secure, true)
	presenceSameSite := http.SameSiteLaxMode
	if secure {
		presenceSameSite = http.SameSiteNoneMode
	}
	ctx.SetSameSite(presenceSameSite)
	ctx.SetCookie(presenceAuthCookieName, "", -1, "/ws/presence", "", secure, true)
}

func AuthRouter(router *gin.RouterGroup, controller AuthController) {
	// POST /guest
	router.POST("/guest", func(ctx *gin.Context) {
		setNoStore(ctx)
		var dto GuestAuthDto
		_ = ctx.ShouldBindJSON(&dto)
		response := controller.service.CreateGuest(&dto)
		controller.setAuthCookies(ctx, response)
		httpx.SendResponse(ctx, response)
	})

	// POST /google
	router.POST("/google", func(ctx *gin.Context) {
		setNoStore(ctx)
		var dto GoogleAuthDto
		if err := ctx.ShouldBindJSON(&dto); err != nil {
			httpx.SendResponse(ctx, httpx.SendData(http.StatusBadRequest, "Invalid Google authentication payload"))
			return
		}
		response := controller.service.GoogleLogin(ctx.Request.Context(), &dto)
		controller.setAuthCookies(ctx, response)
		httpx.SendResponse(ctx, response)
	})

	// POST /refresh
	router.POST("/refresh", func(ctx *gin.Context) {
		setNoStore(ctx)
		refreshToken, _ := ctx.Cookie(controller.refreshCookieName())
		response := controller.service.RefreshSession(refreshToken)
		if response.StatusCode == http.StatusUnauthorized {
			controller.clearAuthCookies(ctx)
		} else {
			controller.setAuthCookies(ctx, response)
		}
		httpx.SendResponse(ctx, response)
	})

	// GET /session (supports Bearer token header)
	router.GET("/session", func(ctx *gin.Context) {
		setNoStore(ctx)
		token := ""
		authHeader := ctx.GetHeader("Authorization")
		if authHeader != "" {
			parts := strings.Split(authHeader, " ")
			if len(parts) == 2 && parts[0] == "Bearer" {
				token = parts[1]
			}
		}

		userID := ""
		if token != "" {
			if claims, err := jwt.ParseToken(token); err == nil && claims != nil {
				userID = claims.UserID
			}
		}

		response := controller.service.GetSession(userID)
		httpx.SendResponse(ctx, response)
	})

	// GET /profile (Protected)
	router.GET("/profile", middleware.Auth(), func(ctx *gin.Context) {
		setNoStore(ctx)
		userID, ok := ctx.Get("user_id")
		if !ok || userID == "" {
			httpx.SendResponse(ctx, httpx.SendData(http.StatusUnauthorized, "User session not found"))
			return
		}

		response := controller.service.GetProfile(userID.(string))
		httpx.SendResponse(ctx, response)
	})

	// POST /register
	router.POST("/register", func(ctx *gin.Context) {
		setNoStore(ctx)
		var dto RegisterDto
		if err := ctx.ShouldBindJSON(&dto); err != nil {
			httpx.SendResponse(ctx, httpx.SendData(http.StatusBadRequest, "Invalid registration payload", err.Error()))
			return
		}

		response := controller.service.Register(&dto)
		controller.setAuthCookies(ctx, response)
		httpx.SendResponse(ctx, response)
	})

	// POST /login
	router.POST("/login", func(ctx *gin.Context) {
		setNoStore(ctx)
		var dto LoginDto
		if err := ctx.ShouldBindJSON(&dto); err != nil {
			httpx.SendResponse(ctx, httpx.SendData(http.StatusBadRequest, "Invalid login credentials", err.Error()))
			return
		}

		response := controller.service.Login(&dto)
		controller.setAuthCookies(ctx, response)
		httpx.SendResponse(ctx, response)
	})

	// POST /logout
	router.POST("/logout", func(ctx *gin.Context) {
		setNoStore(ctx)
		refreshToken, _ := ctx.Cookie(controller.refreshCookieName())
		sessionID := ""
		if authHeader := ctx.GetHeader("Authorization"); authHeader != "" {
			parts := strings.Split(authHeader, " ")
			if len(parts) == 2 && parts[0] == "Bearer" {
				if claims, err := jwt.ParseToken(parts[1]); err == nil && claims != nil {
					sessionID = claims.SessionID
				}
			}
		}
		response := controller.service.Logout(refreshToken, sessionID)
		controller.clearAuthCookies(ctx)
		httpx.SendResponse(ctx, response)
	})

	// POST /logout-all (Protected)
	router.POST("/logout-all", middleware.Auth(), func(ctx *gin.Context) {
		setNoStore(ctx)
		userID, ok := ctx.Get("user_id")
		if !ok || userID == "" {
			httpx.SendResponse(ctx, httpx.SendData(http.StatusUnauthorized, "Unauthorized"))
			return
		}
		response := controller.service.LogoutAll(userID.(string))
		controller.clearAuthCookies(ctx)
		httpx.SendResponse(ctx, response)
	})
}
