package auth

type GuestAuthDto struct {
	Name             string `json:"name" example:"Alex Guest"`
	NativeLanguage   string `json:"nativeLanguage" example:"Spanish"`
	LearningLanguage string `json:"learningLanguage" example:"English"`
}

type RegisterDto struct {
	Name             string `json:"name" binding:"required,min=2" example:"John Doe"`
	Email            string `json:"email" binding:"required,email" example:"john@example.com"`
	Password         string `json:"password" binding:"required,min=6" example:"secret123"`
	NativeLanguage   string `json:"nativeLanguage" example:"Spanish"`
	LearningLanguage string `json:"learningLanguage" example:"English"`
}

type LoginDto struct {
	Email    string `json:"email" binding:"required,email" example:"john@example.com"`
	Password string `json:"password" binding:"required" example:"secret123"`
}

type GoogleAuthDto struct {
	Credential string `json:"credential" binding:"required"`
}

type AuthResponse struct {
	Token        string      `json:"token" example:"eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9..."`
	User         interface{} `json:"user"`
	RefreshToken string      `json:"-"` // Never serialized in JSON; sent only as HttpOnly cookie
	SessionID    string      `json:"-"`
}

type SessionResponse struct {
	Authenticated bool        `json:"authenticated" example:"true"`
	User          interface{} `json:"user"`
}

