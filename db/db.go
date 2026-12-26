package db

import (
	"fmt"
	"log"
	"time"

	"nimble-voice-backend/config"
	"nimble-voice-backend/domain"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

const dedupeActiveParticipantsSQL = `
WITH ranked_active AS (
	SELECT id, ROW_NUMBER() OVER (
		PARTITION BY room_id, user_id
		ORDER BY joined_at DESC, id DESC
	) AS rn
	FROM room_participants
	WHERE left_at IS NULL
)
UPDATE room_participants
SET left_at = NOW()
WHERE id IN (
	SELECT id FROM ranked_active WHERE rn > 1
);`

const createActiveParticipantIndexSQL = `
CREATE UNIQUE INDEX IF NOT EXISTS uq_room_participants_active
ON room_participants (room_id, user_id)
WHERE left_at IS NULL;`

// MigrateRoomMembershipConstraints deduplicates active participant rows and enforces
// partial unique index uq_room_participants_active on (room_id, user_id) WHERE left_at IS NULL.
func MigrateRoomMembershipConstraints(database *gorm.DB) error {
	if err := database.Exec(dedupeActiveParticipantsSQL).Error; err != nil {
		return fmt.Errorf("deduplicate active room_participants: %w", err)
	}

	if err := database.Exec(createActiveParticipantIndexSQL).Error; err != nil {
		return fmt.Errorf("create uq_room_participants_active index: %w", err)
	}

	return nil
}

func ConnectPostgres(cfg *config.Config) (*gorm.DB, error) {
	dsn := fmt.Sprintf(
		"host=%s user=%s password=%s dbname=%s port=%s sslmode=%s TimeZone=%s",
		cfg.DBHost, cfg.DBUser, cfg.DBPassword, cfg.DBName, cfg.DBPort, cfg.DBSSLMode, cfg.DBTimezone,
	)

	var db *gorm.DB
	var err error

	for i := 1; i <= 5; i++ {
		db, err = gorm.Open(postgres.Open(dsn), &gorm.Config{})
		if err == nil {
			log.Println("PostgreSQL database connection established successfully")
			break
		}
		log.Printf("Attempt %d: Retrying PostgreSQL connection in 2 seconds... error: %v", i, err)
		time.Sleep(2 * time.Second)
	}

	if err != nil {
		return nil, err
	}

	// Auto migration across all domain models
	if err := db.AutoMigrate(
		&domain.User{},
		&domain.AuthIdentity{},
		&domain.AuthSession{},
		&domain.AuthRefreshToken{},
		&domain.AuthChallenge{},
		&domain.Room{},
		&domain.RoomParticipant{},
		&domain.ChatMessage{},
		&domain.TopicPrompt{},
	); err != nil {
		log.Printf("AutoMigrate error: %v", err)
	}

	// Enforce active (room_id, user_id) uniqueness after deduplication
	if err := MigrateRoomMembershipConstraints(db); err != nil {
		return nil, err
	}

	// Configure connection pool to eliminate handshake delays on concurrent bursts
	sqlDB, err := db.DB()
	if err == nil {
		sqlDB.SetMaxIdleConns(5)
		sqlDB.SetMaxOpenConns(10)
		sqlDB.SetConnMaxLifetime(time.Hour)
		sqlDB.SetConnMaxIdleTime(15 * time.Minute)
		if pingErr := sqlDB.Ping(); pingErr != nil {
			log.Printf("Warm-up ping warning: %v", pingErr)
		} else {
			log.Println("PostgreSQL connection pool pre-warmed successfully")
		}
	}

	// Seed topic prompts if empty
	seedTopicPrompts(db)

	return db, nil
}

func seedTopicPrompts(db *gorm.DB) {
	var count int64
	db.Model(&domain.TopicPrompt{}).Count(&count)
	if count > 0 {
		return
	}

	defaultPrompts := []domain.TopicPrompt{
		{
			Category: "Daily Life & Icebreakers",
			Icon:     "coffee",
			Title:    "What is the strangest food you have ever tasted?",
			Level:    "Any",
			Tag:      "Food",
		},
		{
			Category: "Daily Life & Icebreakers",
			Icon:     "coffee",
			Title:    "If you could live in any city for a year, where would you choose?",
			Level:    "A2-B1",
			Tag:      "Travel",
		},
		{
			Category: "Tech, AI & Future",
			Icon:     "cpu",
			Title:    "Will AI change language learning forever or do we always need human conversation?",
			Level:    "B2-C1",
			Tag:      "AI",
		},
		{
			Category: "Culture & Philosophy",
			Icon:     "globe",
			Title:    "What is a tradition from your home country that foreign visitors often find surprising?",
			Level:    "B1-B2",
			Tag:      "Culture",
		},
	}

	for _, p := range defaultPrompts {
		_ = db.Create(&p)
	}
}
