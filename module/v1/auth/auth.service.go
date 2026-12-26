package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	mrand "math/rand/v2"
	"net/http"
	"strings"
	"time"

	"nimble-voice-backend/config"
	"nimble-voice-backend/domain"
	"nimble-voice-backend/utils/httpx"
	"nimble-voice-backend/utils/jwt"

	"github.com/lucsky/cuid"
	"google.golang.org/api/idtoken"
	"gorm.io/datatypes"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	SessionAbsoluteTTL = 30 * 24 * time.Hour
	SessionIdleTTL     = 7 * 24 * time.Hour
	googleProvider     = "google"
)

// GenerateGuestID returns a collision-free CUID for guest user accounts.
func GenerateGuestID() string {
	return cuid.New()
}

func generateOpaqueToken() (raw string, hash string, err error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", "", err
	}
	raw = base64.RawURLEncoding.EncodeToString(b)
	return raw, hashOpaqueToken(raw), nil
}

func hashOpaqueToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func normalizeEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}

func isValidGoogleIssuer(iss string) bool {
	return iss == "https://accounts.google.com" || iss == "accounts.google.com"
}

type AuthServiceInterface interface {
	CreateGuest(dto *GuestAuthDto) httpx.APIResponse
	GetSession(userID string) httpx.APIResponse
	GetProfile(userID string) httpx.APIResponse
	Register(dto *RegisterDto) httpx.APIResponse
	Login(dto *LoginDto) httpx.APIResponse
	GoogleLogin(ctx context.Context, dto *GoogleAuthDto) httpx.APIResponse
	RefreshSession(rawRefreshToken string) httpx.APIResponse
	Logout(rawRefreshToken, sessionID string) httpx.APIResponse
	LogoutAll(userID string) httpx.APIResponse
}

type AuthService struct {
	db             *gorm.DB
	googleClientID string
}

func NewAuthService(db *gorm.DB) AuthServiceInterface {
	return NewAuthServiceWithConfig(db, nil)
}

func NewAuthServiceWithConfig(db *gorm.DB, cfg *config.Config) AuthServiceInterface {
	googleClientID := ""
	if cfg != nil {
		googleClientID = strings.TrimSpace(cfg.GoogleClientID)
	}
	return &AuthService{
		db:             db,
		googleClientID: googleClientID,
	}
}

func (s *AuthService) issueSessionTx(tx *gorm.DB, user domain.User) (AuthResponse, error) {
	now := time.Now().UTC()
	sessionID := cuid.New()
	rawRefresh, refreshHash, err := generateOpaqueToken()
	if err != nil {
		return AuthResponse{}, err
	}

	session := domain.AuthSession{
		ID:                sessionID,
		UserID:            user.ID,
		CreatedAt:         now,
		AbsoluteExpiresAt: now.Add(SessionAbsoluteTTL),
		IdleExpiresAt:     now.Add(SessionIdleTTL),
		LastUsedAt:        now,
	}
	if err := tx.Create(&session).Error; err != nil {
		return AuthResponse{}, err
	}

	refreshRecord := domain.AuthRefreshToken{
		ID:        cuid.New(),
		SessionID: sessionID,
		TokenHash: refreshHash,
		CreatedAt: now,
		ExpiresAt: session.AbsoluteExpiresAt,
	}
	if err := tx.Create(&refreshRecord).Error; err != nil {
		return AuthResponse{}, err
	}

	emailStr := ""
	if user.Email != nil {
		emailStr = *user.Email
	}
	accessToken, err := jwt.GenerateSessionToken(user.ID, sessionID, emailStr, user.Role, "", "", jwt.AccessTokenTTL)
	if err != nil {
		return AuthResponse{}, err
	}

	return AuthResponse{
		Token:        accessToken,
		User:         user,
		RefreshToken: rawRefresh,
		SessionID:    sessionID,
	}, nil
}

func (s *AuthService) CreateGuest(dto *GuestAuthDto) httpx.APIResponse {
	randomNum := mrand.IntN(9000) + 1000

	name := strings.TrimSpace(dto.Name)
	if name == "" {
		name = fmt.Sprintf("Guest #%d", randomNum)
	}

	nativeLang := strings.TrimSpace(dto.NativeLanguage)
	if nativeLang == "" {
		nativeLang = "English"
	}

	learningLang := strings.TrimSpace(dto.LearningLanguage)
	if learningLang == "" {
		learningLang = "Spanish"
	}

	portfolioBytes, _ := json.Marshal(map[string]string{
		nativeLang:   "NATIVE",
		learningLang: "A1",
	})

	guestUser := domain.User{
		ID:               GenerateGuestID(),
		Name:             name,
		AvatarURL:        "",
		Location:         "Global",
		NativeLanguage:   nativeLang,
		LearningLanguage: learningLang,
		IsVerified:       false,
		IsGuest:          true,
		Role:             "user",
		Karma:            0,
		HoursSpoken:      0,
		Streak:           1,
		CEFRPortfolio:    datatypes.JSON(portfolioBytes),
	}

	var authResp AuthResponse
	err := s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&guestUser).Error; err != nil {
			return err
		}
		var err error
		authResp, err = s.issueSessionTx(tx, guestUser)
		return err
	})
	if err != nil {
		return httpx.InternalError("auth.create_guest", err, "Failed to create guest session")
	}

	return httpx.SendData(http.StatusCreated, "Guest session created successfully", authResp)
}

func (s *AuthService) GetSession(userID string) httpx.APIResponse {
	if userID == "" {
		return httpx.SendData(http.StatusOK, "No active session", SessionResponse{
			Authenticated: false,
			User:          nil,
		})
	}

	var user domain.User
	if err := s.db.Where("id = ?", userID).First(&user).Error; err != nil {
		return httpx.SendData(http.StatusOK, "Session expired or invalid", SessionResponse{
			Authenticated: false,
			User:          nil,
		})
	}

	return httpx.SendData(http.StatusOK, "Active session retrieved", SessionResponse{
		Authenticated: true,
		User:          user,
	})
}

func (s *AuthService) GetProfile(userID string) httpx.APIResponse {
	var user domain.User
	if err := s.db.Where("id = ?", userID).First(&user).Error; err != nil {
		return httpx.SendData(http.StatusNotFound, "User profile not found")
	}

	var totalRoomsJoined int64
	s.db.Model(&domain.RoomParticipant{}).Where("user_id = ?", userID).Count(&totalRoomsJoined)

	return httpx.SendData(http.StatusOK, "Profile retrieved successfully", map[string]interface{}{
		"id":                    user.ID,
		"name":                  user.Name,
		"email":                 user.Email,
		"avatarUrl":             user.AvatarURL,
		"location":              user.Location,
		"nativeLanguage":        user.NativeLanguage,
		"learningLanguage":      user.LearningLanguage,
		"isVerified":            user.IsVerified,
		"isGuest":               user.IsGuest,
		"role":                  user.Role,
		"karma":                 user.Karma,
		"hoursSpoken":           user.HoursSpoken,
		"streak":                user.Streak,
		"cefrPortfolio":         user.CEFRPortfolio,
		"totalRoomsJoined":      totalRoomsJoined,
		"frequentPartnersCount": 6,
	})
}

func (s *AuthService) Register(dto *RegisterDto) httpx.APIResponse {
	email := normalizeEmail(dto.Email)
	var count int64
	s.db.Model(&domain.User{}).Where("email = ?", email).Count(&count)
	if count > 0 {
		return httpx.SendData(http.StatusBadRequest, "Unable to complete registration with those details")
	}

	nativeLang := strings.TrimSpace(dto.NativeLanguage)
	if nativeLang == "" {
		nativeLang = "English"
	}
	learningLang := strings.TrimSpace(dto.LearningLanguage)
	if learningLang == "" {
		learningLang = "Spanish"
	}

	portfolioBytes, _ := json.Marshal(map[string]string{
		nativeLang:   "NATIVE",
		learningLang: "A1",
	})

	password := dto.Password
	user := domain.User{
		Name:             strings.TrimSpace(dto.Name),
		Email:            &email,
		Password:         &password,
		AvatarURL:        "",
		Location:         "Global",
		NativeLanguage:   nativeLang,
		LearningLanguage: learningLang,
		IsVerified:       false,
		IsGuest:          false,
		Role:             "user",
		Karma:            10,
		HoursSpoken:      0,
		Streak:           1,
		CEFRPortfolio:    datatypes.JSON(portfolioBytes),
	}

	var authResp AuthResponse
	err := s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&user).Error; err != nil {
			return err
		}
		var err error
		authResp, err = s.issueSessionTx(tx, user)
		return err
	})
	if err != nil {
		return httpx.InternalError("auth.register", err, "Failed to register user")
	}

	return httpx.SendData(http.StatusCreated, "User registered successfully", authResp)
}

func (s *AuthService) Login(dto *LoginDto) httpx.APIResponse {
	email := normalizeEmail(dto.Email)
	var user domain.User
	if err := s.db.Where("email = ?", email).First(&user).Error; err != nil {
		return httpx.SendData(http.StatusUnauthorized, "Invalid email or password")
	}

	if !user.ComparePassword(dto.Password) {
		return httpx.SendData(http.StatusUnauthorized, "Invalid email or password")
	}

	var authResp AuthResponse
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var err error
		authResp, err = s.issueSessionTx(tx, user)
		return err
	})
	if err != nil {
		return httpx.InternalError("auth.login_session", err, "Failed to create login session")
	}

	return httpx.SendData(http.StatusOK, "Login successful", authResp)
}

func (s *AuthService) GoogleLogin(ctx context.Context, dto *GoogleAuthDto) httpx.APIResponse {
	if s.googleClientID == "" {
		return httpx.SendData(http.StatusServiceUnavailable, "Google Sign-In is not configured on the server")
	}

	credential := strings.TrimSpace(dto.Credential)
	if credential == "" {
		return httpx.SendData(http.StatusBadRequest, "Google credential is required")
	}

	payload, err := idtoken.Validate(ctx, credential, s.googleClientID)
	if err != nil || payload == nil {
		return httpx.SendData(http.StatusUnauthorized, "Invalid or expired Google credential")
	}
	if !isValidGoogleIssuer(payload.Issuer) {
		return httpx.SendData(http.StatusUnauthorized, "Invalid Google token issuer")
	}
	subject := strings.TrimSpace(payload.Subject)
	if subject == "" {
		return httpx.SendData(http.StatusUnauthorized, "Invalid Google account subject")
	}

	emailVerified, _ := payload.Claims["email_verified"].(bool)
	rawEmail, _ := payload.Claims["email"].(string)
	normalizedEmail := normalizeEmail(rawEmail)
	rawName, _ := payload.Claims["name"].(string)
	displayName := strings.TrimSpace(rawName)
	if displayName == "" && normalizedEmail != "" {
		if idx := strings.Index(normalizedEmail, "@"); idx > 0 {
			displayName = normalizedEmail[:idx]
		}
	}
	if displayName == "" {
		displayName = "Google Learner"
	}

	var (
		authResp       AuthResponse
		conflictExists bool
	)
	err = s.db.Transaction(func(tx *gorm.DB) error {
		// 1. Lookup strictly by (provider, provider_subject). Never auto-link solely by matching email.
		var identity domain.AuthIdentity
		lookupErr := tx.Where("provider = ? AND provider_subject = ?", googleProvider, subject).
			First(&identity).Error
		if lookupErr == nil {
			var user domain.User
			if err := tx.Where("id = ?", identity.UserID).First(&user).Error; err != nil {
				return err
			}
			var err error
			authResp, err = s.issueSessionTx(tx, user)
			return err
		}
		if !errors.Is(lookupErr, gorm.ErrRecordNotFound) {
			return lookupErr
		}

		// 2. If the email already exists on a different local account, refuse implicit linking.
		var emailPtr *string
		if normalizedEmail != "" && emailVerified {
			var count int64
			if err := tx.Model(&domain.User{}).Where("email = ?", normalizedEmail).Count(&count).Error; err != nil {
				return err
			}
			if count > 0 {
				conflictExists = true
				return nil
			}
			emailPtr = &normalizedEmail
		}

		// 3. Create new user + Google identity atomically (no placeholder avatar).
		portfolioBytes, _ := json.Marshal(map[string]string{
			"English": "NATIVE",
			"Spanish": "A1",
		})
		user := domain.User{
			ID:               cuid.New(),
			Name:             displayName,
			Email:            emailPtr,
			AvatarURL:        "",
			Location:         "Global",
			NativeLanguage:   "English",
			LearningLanguage: "Spanish",
			IsVerified:       emailVerified,
			IsGuest:          false,
			Role:             "user",
			Karma:            10,
			HoursSpoken:      0,
			Streak:           1,
			CEFRPortfolio:    datatypes.JSON(portfolioBytes),
		}
		if err := tx.Create(&user).Error; err != nil {
			return err
		}

		newIdentity := domain.AuthIdentity{
			ID:              cuid.New(),
			UserID:          user.ID,
			Provider:        googleProvider,
			ProviderSubject: subject,
		}
		if err := tx.Create(&newIdentity).Error; err != nil {
			return err
		}

		var err error
		authResp, err = s.issueSessionTx(tx, user)
		return err
	})
	if conflictExists {
		return httpx.SendData(http.StatusConflict, "An account with this email already exists. Sign in with your password to link Google.")
	}
	if err != nil {
		return httpx.InternalError("auth.google_login", err, "Failed to complete Google Sign-In")
	}

	return httpx.SendData(http.StatusOK, "Google Sign-In successful", authResp)
}

func (s *AuthService) RefreshSession(rawRefreshToken string) httpx.APIResponse {
	rawRefreshToken = strings.TrimSpace(rawRefreshToken)
	if rawRefreshToken == "" {
		return httpx.SendData(http.StatusUnauthorized, "Missing refresh token")
	}
	tokenHash := hashOpaqueToken(rawRefreshToken)
	now := time.Now().UTC()

	var (
		authResp       AuthResponse
		reuseDetected  bool
		sessionInvalid bool
	)
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var rt domain.AuthRefreshToken
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("token_hash = ?", tokenHash).
			First(&rt).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				sessionInvalid = true
				return nil
			}
			return err
		}

		var session domain.AuthSession
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ?", rt.SessionID).
			First(&session).Error; err != nil {
			sessionInvalid = true
			return nil
		}

		// Reuse detection: a consumed token was presented again -> revoke entire session family.
		if rt.ConsumedAt != nil {
			reuseDetected = true
			return tx.Model(&session).Updates(map[string]interface{}{
				"revoked_at":        now,
				"revocation_reason": "refresh_token_reuse",
			}).Error
		}

		if session.RevokedAt != nil || now.After(session.AbsoluteExpiresAt) || now.After(session.IdleExpiresAt) || now.After(rt.ExpiresAt) {
			sessionInvalid = true
			return nil
		}

		if err := tx.Model(&rt).Update("consumed_at", now).Error; err != nil {
			return err
		}

		nextRaw, nextHash, err := generateOpaqueToken()
		if err != nil {
			return err
		}
		nextIdle := now.Add(SessionIdleTTL)
		if nextIdle.After(session.AbsoluteExpiresAt) {
			nextIdle = session.AbsoluteExpiresAt
		}
		if err := tx.Model(&session).Updates(map[string]interface{}{
			"last_used_at":    now,
			"idle_expires_at": nextIdle,
		}).Error; err != nil {
			return err
		}

		nextRT := domain.AuthRefreshToken{
			ID:        cuid.New(),
			SessionID: session.ID,
			TokenHash: nextHash,
			CreatedAt: now,
			ExpiresAt: session.AbsoluteExpiresAt,
		}
		if err := tx.Create(&nextRT).Error; err != nil {
			return err
		}

		var user domain.User
		if err := tx.Where("id = ?", session.UserID).First(&user).Error; err != nil {
			return err
		}
		emailStr := ""
		if user.Email != nil {
			emailStr = *user.Email
		}
		accessToken, err := jwt.GenerateSessionToken(user.ID, session.ID, emailStr, user.Role, "", "", jwt.AccessTokenTTL)
		if err != nil {
			return err
		}
		authResp = AuthResponse{
			Token:        accessToken,
			User:         user,
			RefreshToken: nextRaw,
			SessionID:    session.ID,
		}
		return nil
	})
	if err != nil {
		return httpx.InternalError("auth.refresh", err, "Failed to refresh session")
	}
	if reuseDetected {
		log.Printf("[SECURITY] Refresh token reuse detected; session family revoked")
		return httpx.SendData(http.StatusUnauthorized, "Session revoked due to token reuse")
	}
	if sessionInvalid {
		return httpx.SendData(http.StatusUnauthorized, "Invalid or expired refresh session")
	}

	return httpx.SendData(http.StatusOK, "Session refreshed", authResp)
}

func (s *AuthService) Logout(rawRefreshToken, sessionID string) httpx.APIResponse {
	now := time.Now().UTC()
	if rawRefreshToken != "" {
		hash := hashOpaqueToken(strings.TrimSpace(rawRefreshToken))
		var rt domain.AuthRefreshToken
		if err := s.db.Where("token_hash = ?", hash).First(&rt).Error; err == nil {
			_ = s.db.Model(&domain.AuthSession{}).
				Where("id = ? AND revoked_at IS NULL", rt.SessionID).
				Updates(map[string]interface{}{
					"revoked_at":        now,
					"revocation_reason": "logout",
				}).Error
		}
	} else if sessionID != "" {
		_ = s.db.Model(&domain.AuthSession{}).
			Where("id = ? AND revoked_at IS NULL", sessionID).
			Updates(map[string]interface{}{
				"revoked_at":        now,
				"revocation_reason": "logout",
			}).Error
	}
	return httpx.SendData(http.StatusOK, "Logged out successfully", map[string]interface{}{"success": true})
}

func (s *AuthService) LogoutAll(userID string) httpx.APIResponse {
	if userID == "" {
		return httpx.SendData(http.StatusUnauthorized, "Unauthorized")
	}
	now := time.Now().UTC()
	_ = s.db.Model(&domain.AuthSession{}).
		Where("user_id = ? AND revoked_at IS NULL", userID).
		Updates(map[string]interface{}{
			"revoked_at":        now,
			"revocation_reason": "logout_all",
		}).Error
	return httpx.SendData(http.StatusOK, "All sessions revoked", map[string]interface{}{"success": true})
}
