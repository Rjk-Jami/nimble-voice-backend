package domain

import "time"

// AuthIdentity links an external identity provider (e.g. "google") and its immutable subject ID to a local User.
type AuthIdentity struct {
	ID              string    `gorm:"column:id;primaryKey" json:"id"`
	UserID          string    `gorm:"column:user_id;not null;index" json:"user_id"`
	Provider        string    `gorm:"column:provider;not null;type:varchar(40);uniqueIndex:idx_auth_identity_provider_subject,priority:1" json:"provider"`
	ProviderSubject string    `gorm:"column:provider_subject;not null;type:varchar(255);uniqueIndex:idx_auth_identity_provider_subject,priority:2" json:"provider_subject"`
	CreatedAt       time.Time `gorm:"column:created_at;autoCreateTime" json:"created_at"`

	User User `gorm:"foreignKey:UserID;constraint:OnDelete:CASCADE" json:"-"`
}

func (AuthIdentity) TableName() string {
	return "auth_identities"
}

// AuthSession represents one durable login/device session.
type AuthSession struct {
	ID                string     `gorm:"column:id;primaryKey" json:"id"`
	UserID            string     `gorm:"column:user_id;not null;index" json:"user_id"`
	CreatedAt         time.Time  `gorm:"column:created_at;autoCreateTime" json:"created_at"`
	AbsoluteExpiresAt time.Time  `gorm:"column:absolute_expires_at;not null;index" json:"absolute_expires_at"`
	IdleExpiresAt     time.Time  `gorm:"column:idle_expires_at;not null;index" json:"idle_expires_at"`
	LastUsedAt        time.Time  `gorm:"column:last_used_at;not null" json:"last_used_at"`
	RevokedAt         *time.Time `gorm:"column:revoked_at" json:"revoked_at,omitempty"`
	RevocationReason  string     `gorm:"column:revocation_reason;type:varchar(100)" json:"revocation_reason,omitempty"`

	User User `gorm:"foreignKey:UserID;constraint:OnDelete:CASCADE" json:"-"`
}

func (AuthSession) TableName() string {
	return "auth_sessions"
}

// AuthRefreshToken stores a SHA-256 hash of a rotating opaque refresh token within a session family.
type AuthRefreshToken struct {
	ID         string     `gorm:"column:id;primaryKey" json:"id"`
	SessionID  string     `gorm:"column:session_id;not null;index" json:"session_id"`
	TokenHash  string     `gorm:"column:token_hash;not null;type:varchar(64);uniqueIndex" json:"-"`
	CreatedAt  time.Time  `gorm:"column:created_at;autoCreateTime" json:"created_at"`
	ExpiresAt  time.Time  `gorm:"column:expires_at;not null;index" json:"expires_at"`
	ConsumedAt *time.Time `gorm:"column:consumed_at" json:"consumed_at,omitempty"`

	Session AuthSession `gorm:"foreignKey:SessionID;constraint:OnDelete:CASCADE" json:"-"`
}

func (AuthRefreshToken) TableName() string {
	return "auth_refresh_tokens"
}

// AuthChallenge stores short-lived single-use verification or password-reset token hashes.
type AuthChallenge struct {
	ID         string     `gorm:"column:id;primaryKey" json:"id"`
	UserID     string     `gorm:"column:user_id;not null;index" json:"user_id"`
	Purpose    string     `gorm:"column:purpose;not null;type:varchar(40)" json:"purpose"`
	TokenHash  string     `gorm:"column:token_hash;not null;type:varchar(64);uniqueIndex" json:"-"`
	ExpiresAt  time.Time  `gorm:"column:expires_at;not null;index" json:"expires_at"`
	ConsumedAt *time.Time `gorm:"column:consumed_at" json:"consumed_at,omitempty"`
	CreatedAt  time.Time  `gorm:"column:created_at;autoCreateTime" json:"created_at"`

	User User `gorm:"foreignKey:UserID;constraint:OnDelete:CASCADE" json:"-"`
}

func (AuthChallenge) TableName() string {
	return "auth_challenges"
}
