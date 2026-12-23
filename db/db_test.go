package db

import (
	"os"
	"strings"
	"testing"

	"nimble-voice-backend/domain"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestMigrateRoomMembershipConstraints_SQLStatements(t *testing.T) {
	room := &domain.Room{
		Title:    "Migration Test Room",
		Language: "English",
		HostID:   "host-test",
	}
	if err := room.BeforeCreate(nil); err != nil {
		t.Fatalf("BeforeCreate returned unexpected error: %v", err)
	}
	if room.Version != 1 {
		t.Fatalf("expected Room.Version to initialize to 1, got %d", room.Version)
	}
	if room.IsLocked {
		t.Fatalf("expected Room.IsLocked to initialize to false, got true")
	}

	requiredDedupeFragments := []string{
		"WITH ranked_active",
		"ROW_NUMBER()",
		"WHERE left_at IS NULL",
		"UPDATE room_participants",
	}
	for _, frag := range requiredDedupeFragments {
		if !strings.Contains(dedupeActiveParticipantsSQL, frag) {
			t.Errorf("dedupeActiveParticipantsSQL missing required fragment %q", frag)
		}
	}

	requiredIndexFragments := []string{
		"CREATE UNIQUE INDEX IF NOT EXISTS uq_room_participants_active",
		"ON room_participants (room_id, user_id)",
		"WHERE left_at IS NULL",
	}
	for _, frag := range requiredIndexFragments {
		if !strings.Contains(createActiveParticipantIndexSQL, frag) {
			t.Errorf("createActiveParticipantIndexSQL missing required fragment %q", frag)
		}
	}

	if dsn := os.Getenv("TEST_DATABASE_URL"); dsn != "" {
		testDB, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
		if err != nil {
			t.Fatalf("failed to open TEST_DATABASE_URL: %v", err)
		}
		if err := testDB.AutoMigrate(&domain.User{}, &domain.Room{}, &domain.RoomParticipant{}); err != nil {
			t.Fatalf("AutoMigrate failed: %v", err)
		}
		for i := 1; i <= 2; i++ {
			if err := MigrateRoomMembershipConstraints(testDB); err != nil {
				t.Fatalf("MigrateRoomMembershipConstraints run %d failed: %v", i, err)
			}
		}
	}
}
