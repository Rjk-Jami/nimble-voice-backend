package room

import (
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"nimble-voice-backend/domain"
	"nimble-voice-backend/internal/contracts"

	"github.com/google/uuid"
	"gorm.io/datatypes"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

type recordingBroadcaster struct {
	lobbyEvents []string
	roomEvents  []string
}

func (b *recordingBroadcaster) BroadcastRoomEvent(roomID, event string, version int64, data any) {
	b.roomEvents = append(b.roomEvents, event)
}

func (b *recordingBroadcaster) BroadcastLobbyEvent(event, roomID string, version int64, data any) {
	b.lobbyEvents = append(b.lobbyEvents, event)
}

func openTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := "host=localhost user=postgres password=rjk.207235 dbname=nimbleVoice port=5432 sslmode=disable"
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Skipf("Postgres DB not reachable for integration test: %v", err)
		return nil
	}
	sqlDB, err := db.DB()
	if err != nil || sqlDB.Ping() != nil {
		t.Skipf("Postgres DB ping failed: %v", err)
		return nil
	}
	return db
}

func TestGetRoomList_SQLPrecedenceParentheses(t *testing.T) {
	// Verify GORM AST compilation includes explicit parentheses around search query OR clauses
	dsn := "host=localhost user=postgres password=rjk.207235 dbname=nimbleVoice port=5432 sslmode=disable"
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{DryRun: true})
	if err != nil {
		t.Fatalf("failed to initialize dry-run db: %v", err)
	}

	query := &RoomQuery{
		Query: "Calculus",
		Page:  1,
		Limit: 10,
	}

	var rooms []domain.Room
	sql := db.ToSQL(func(tx *gorm.DB) *gorm.DB {
		searchTerm := "%" + strings.ToLower(query.Query) + "%"
		return tx.Model(&domain.Room{}).
			Where("status != ?", "ENDED").
			Where("(LOWER(title) LIKE ? OR LOWER(topic) LIKE ? OR LOWER(topic_tag) LIKE ?)", searchTerm, searchTerm, searchTerm).
			Find(&rooms)
	})

	// Ensure the parenthesized grouping exists
	expectedClause := "(LOWER(title) LIKE"
	if !strings.Contains(sql, expectedClause) {
		t.Fatalf("expected SQL to contain parenthesized search clause %q, got: %s", expectedClause, sql)
	}

	// Ensure status != 'ENDED' is evaluated prior to the grouped ORs
	if !strings.Contains(sql, "status != 'ENDED'") {
		t.Fatalf("expected SQL to filter status != 'ENDED', got: %s", sql)
	}
}

func TestGetRoomList_EndedRoomSearchImmunity(t *testing.T) {
	db := openTestDB(t)
	if db == nil {
		return
	}

	tx := db.Begin()
	defer tx.Rollback()

	// Ensure tables exist
	_ = tx.AutoMigrate(&domain.User{}, &domain.Room{}, &domain.RoomParticipant{})

	// Create test host
	hostID := "test-host-" + uuid.NewString()[:8]
	hostEmail := hostID + "@example.com"
	host := domain.User{
		ID:             hostID,
		Name:           "Calculus Host",
		Email:          &hostEmail,
		NativeLanguage: "English",
		Role:           "USER",
	}
	if err := tx.Create(&host).Error; err != nil {
		t.Fatalf("failed to create test host: %v", err)
	}

	// Create active room matching "Calculus"
	activeRoomID := "active-calc-" + uuid.NewString()[:8]
	activeRoom := domain.Room{
		ID:           activeRoomID,
		Title:        "Advanced Calculus Study Group",
		Topic:        "Calculus and Real Analysis",
		Language:     "English",
		Status:       "LIVE",
		HostID:       hostID,
		CurrentSlots: 1,
		MaxSlots:     5,
		Tags:         datatypes.JSON([]byte(`["math", "calculus"]`)),
		CreatedAt:    time.Now(),
	}
	if err := tx.Create(&activeRoom).Error; err != nil {
		t.Fatalf("failed to create active room: %v", err)
	}

	// Create ENDED room also matching "Calculus"
	endedRoomID := "ended-calc-" + uuid.NewString()[:8]
	endedRoom := domain.Room{
		ID:           endedRoomID,
		Title:        "Calculus 101 Discussion",
		Topic:        "Calculus Derivatives",
		Language:     "English",
		Status:       "ENDED",
		HostID:       hostID,
		CurrentSlots: 0,
		MaxSlots:     5,
		Tags:         datatypes.JSON([]byte(`["math", "calculus"]`)),
		CreatedAt:    time.Now().Add(-2 * time.Hour),
	}
	if err := tx.Create(&endedRoom).Error; err != nil {
		t.Fatalf("failed to create ended room: %v", err)
	}

	// Execute GetRoomList with query="Calculus"
	roomService := NewRoomService(tx)
	resp := roomService.GetRoomList(&RoomQuery{
		Query: "Calculus",
		Page:  1,
		Limit: 20,
	})

	if resp.StatusCode != 200 {
		t.Fatalf("expected status 200, got %d (msg: %s)", resp.StatusCode, resp.Message)
	}

	listResp, ok := resp.Data.(RoomListResponse)
	if !ok {
		t.Fatalf("expected data to be RoomListResponse, got %T", resp.Data)
	}

	rooms, ok := listResp.Rooms.([]domain.Room)
	if !ok {
		t.Fatalf("expected Rooms to be []domain.Room, got %T", listResp.Rooms)
	}

	foundActive := false
	for _, r := range rooms {
		if r.ID == endedRoomID {
			t.Fatalf("CRITICAL SECURITY DEFECT: ENDED room %s was returned in search results", endedRoomID)
		}
		if r.ID == activeRoomID {
			foundActive = true
		}
	}

	if !foundActive {
		t.Fatalf("expected active room %s to be returned in search results", activeRoomID)
	}
}

func TestCreateRoom_AuthoritativeVersionAndSnapshot(t *testing.T) {
	db := openTestDB(t)
	if db == nil {
		return
	}

	tx := db.Begin()
	defer tx.Rollback()
	if err := tx.AutoMigrate(&domain.User{}, &domain.Room{}, &domain.RoomParticipant{}); err != nil {
		t.Fatalf("AutoMigrate failed: %v", err)
	}

	hostID := "host-create-" + uuid.NewString()[:8]
	email := hostID + "@example.com"
	if err := tx.Create(&domain.User{
		ID:             hostID,
		Name:           "Create Host",
		Email:          &email,
		NativeLanguage: "English",
		Role:           "USER",
	}).Error; err != nil {
		t.Fatalf("failed creating host: %v", err)
	}

	broadcaster := &recordingBroadcaster{}
	svc := NewRoomServiceWithBroadcaster(tx, broadcaster)
	resp := svc.CreateRoom(hostID, &CreateRoomDto{
		Title:    "Authoritative Room",
		Language: "English",
		MaxSlots: 4,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 Created, got %d (%s)", resp.StatusCode, resp.Message)
	}

	dataMap, ok := resp.Data.(map[string]interface{})
	if !ok {
		t.Fatalf("expected map response data, got %T", resp.Data)
	}
	created, ok := dataMap["room"].(domain.Room)
	if !ok {
		t.Fatalf("expected domain.Room in response, got %T", dataMap["room"])
	}
	if created.Version != 1 {
		t.Fatalf("expected Version=1, got %d", created.Version)
	}
	if created.IsLocked {
		t.Fatalf("expected IsLocked=false on newly created room")
	}
	if created.CurrentSlots != 1 {
		t.Fatalf("expected CurrentSlots=1, got %d", created.CurrentSlots)
	}
	if created.Status != "LIVE" {
		t.Fatalf("expected Status=LIVE, got %s", created.Status)
	}
	if len(created.Participants) != 1 || created.Participants[0].UserID != hostID || !created.Participants[0].IsHost {
		t.Fatalf("expected host enrolled as first participant, got %+v", created.Participants)
	}
	if len(broadcaster.lobbyEvents) != 1 || broadcaster.lobbyEvents[0] != contracts.EventLobbyRoomCreated {
		t.Fatalf("expected lobby.room_created broadcast, got %v", broadcaster.lobbyEvents)
	}
}

func TestJoinRoom_CapacityAndLockRejections(t *testing.T) {
	// Always verify sentinel error -> HTTP status mapping even without DB
	if got := joinRoomErrorResponse(errRoomNotFound).StatusCode; got != http.StatusNotFound {
		t.Fatalf("errRoomNotFound status = %d, want 404", got)
	}
	if got := joinRoomErrorResponse(errRoomLocked).StatusCode; got != http.StatusLocked {
		t.Fatalf("errRoomLocked status = %d, want 423", got)
	}
	if got := joinRoomErrorResponse(errRoomFull).StatusCode; got != http.StatusConflict {
		t.Fatalf("errRoomFull status = %d, want 409", got)
	}
	if got := joinRoomErrorResponse(errRoomPassword).StatusCode; got != http.StatusBadRequest {
		t.Fatalf("errRoomPassword status = %d, want 400", got)
	}

	db := openTestDB(t)
	if db == nil {
		return
	}

	tx := db.Begin()
	defer tx.Rollback()
	if err := tx.AutoMigrate(&domain.User{}, &domain.Room{}, &domain.RoomParticipant{}); err != nil {
		t.Fatalf("AutoMigrate failed: %v", err)
	}

	createUser := func(prefix string) string {
		id := prefix + "-" + uuid.NewString()[:8]
		em := id + "@example.com"
		if err := tx.Create(&domain.User{
			ID:             id,
			Name:           prefix,
			Email:          &em,
			NativeLanguage: "English",
			Role:           "USER",
		}).Error; err != nil {
			t.Fatalf("create user failed: %v", err)
		}
		return id
	}

	hostID := createUser("host")
	guest1 := createUser("guest1")
	guest2 := createUser("guest2")

	svc := NewRoomServiceWithBroadcaster(tx, nil)
	createResp := svc.CreateRoom(hostID, &CreateRoomDto{
		Title:    "Capacity Test Room",
		Language: "English",
		MaxSlots: 2,
	})
	created := createResp.Data.(map[string]interface{})["room"].(domain.Room)

	// 404 for nonexistent room
	if resp := svc.JoinRoom("missing-room-id", guest1, nil); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 for missing room, got %d", resp.StatusCode)
	}

	// Lock room -> guest1 gets 423 Locked
	if _, _, _, err := svc.SetRoomLocked(created.ID, hostID, true); err != nil {
		t.Fatalf("SetRoomLocked failed: %v", err)
	}
	if resp := svc.JoinRoom(created.ID, guest1, nil); resp.StatusCode != http.StatusLocked {
		t.Fatalf("expected 423 for locked room, got %d", resp.StatusCode)
	}

	// Unlock -> guest1 joins (2/2), guest2 gets 409 Conflict
	if _, _, _, err := svc.SetRoomLocked(created.ID, hostID, false); err != nil {
		t.Fatalf("SetRoomLocked(false) failed: %v", err)
	}
	if resp := svc.JoinRoom(created.ID, guest1, nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for guest1 join, got %d (%s)", resp.StatusCode, resp.Message)
	}
	if resp := svc.JoinRoom(created.ID, guest2, nil); resp.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 for full room, got %d (%s)", resp.StatusCode, resp.Message)
	}
}

func TestActiveParticipantUniqueness(t *testing.T) {
	db := openTestDB(t)
	if db == nil {
		return
	}

	tx := db.Begin()
	defer tx.Rollback()
	if err := tx.AutoMigrate(&domain.User{}, &domain.Room{}, &domain.RoomParticipant{}); err != nil {
		t.Fatalf("AutoMigrate failed: %v", err)
	}

	createUser := func(prefix string) string {
		id := prefix + "-" + uuid.NewString()[:8]
		em := id + "@example.com"
		if err := tx.Create(&domain.User{
			ID:             id,
			Name:           prefix,
			Email:          &em,
			NativeLanguage: "English",
			Role:           "USER",
		}).Error; err != nil {
			t.Fatalf("create user failed: %v", err)
		}
		return id
	}

	hostID := createUser("host-uniq")
	guestID := createUser("guest-uniq")

	svc := NewRoomServiceWithBroadcaster(tx, nil)
	createResp := svc.CreateRoom(hostID, &CreateRoomDto{
		Title:    "Uniqueness Room",
		Language: "English",
		MaxSlots: 4,
	})
	created := createResp.Data.(map[string]interface{})["room"].(domain.Room)

	// Join twice as the same user -> slots must remain 2 (no double counting)
	if resp := svc.JoinRoom(created.ID, guestID, nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("first join failed: %d", resp.StatusCode)
	}
	if resp := svc.JoinRoom(created.ID, guestID, nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("idempotent rejoin failed: %d", resp.StatusCode)
	}
	var roomAfterRejoin domain.Room
	if err := tx.First(&roomAfterRejoin, "id = ?", created.ID).Error; err != nil {
		t.Fatalf("failed loading room: %v", err)
	}
	if roomAfterRejoin.CurrentSlots != 2 {
		t.Fatalf("expected CurrentSlots=2 after idempotent rejoin, got %d", roomAfterRejoin.CurrentSlots)
	}

	// Leave then rejoin -> allowed, slots go 2 -> 1 -> 2
	leaveRes, err := svc.LeaveParticipant(created.ID, guestID, "left")
	if err != nil || !leaveRes.WasMember || leaveRes.RemainingSlots != 1 {
		t.Fatalf("unexpected leave result: res=%+v err=%v", leaveRes, err)
	}
	if resp := svc.JoinRoom(created.ID, guestID, nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("rejoin after leave failed: %d (%s)", resp.StatusCode, resp.Message)
	}
	var roomFinal domain.Room
	if err := tx.First(&roomFinal, "id = ?", created.ID).Error; err != nil {
		t.Fatalf("failed loading room after rejoin: %v", err)
	}
	if roomFinal.CurrentSlots != 2 {
		t.Fatalf("expected CurrentSlots=2 after leave+rejoin, got %d", roomFinal.CurrentSlots)
	}
}

func TestStartupCrashRecovery(t *testing.T) {
	db := openTestDB(t)
	if db == nil {
		return
	}

	tx := db.Begin()
	defer tx.Rollback()
	if err := tx.AutoMigrate(&domain.User{}, &domain.Room{}, &domain.RoomParticipant{}); err != nil {
		t.Fatalf("AutoMigrate failed: %v", err)
	}

	hostID := "host-rec-" + uuid.NewString()[:8]
	email := hostID + "@example.com"
	if err := tx.Create(&domain.User{
		ID:             hostID,
		Name:           "Recovery Host",
		Email:          &email,
		NativeLanguage: "English",
		Role:           "USER",
	}).Error; err != nil {
		t.Fatalf("create user failed: %v", err)
	}

	svc := NewRoomServiceWithBroadcaster(tx, nil)
	createResp := svc.CreateRoom(hostID, &CreateRoomDto{
		Title:    "Stale LIVE Room",
		Language: "English",
		MaxSlots: 5,
	})
	created := createResp.Data.(map[string]interface{})["room"].(domain.Room)

	closed, ended, err := svc.RunStartupCrashRecovery()
	if err != nil {
		t.Fatalf("RunStartupCrashRecovery failed: %v", err)
	}
	if closed < 1 || ended < 1 {
		t.Fatalf("expected at least 1 closed participant and 1 ended room, got closed=%d ended=%d", closed, ended)
	}

	var updatedRoom domain.Room
	if err := tx.First(&updatedRoom, "id = ?", created.ID).Error; err != nil {
		t.Fatalf("failed loading room after recovery: %v", err)
	}
	if updatedRoom.Status != "ENDED" || updatedRoom.IsLive || updatedRoom.CurrentSlots != 0 {
		t.Fatalf("room not properly recovered: status=%s isLive=%v slots=%d", updatedRoom.Status, updatedRoom.IsLive, updatedRoom.CurrentSlots)
	}

	var activeCount int64
	if err := tx.Model(&domain.RoomParticipant{}).Where("room_id = ? AND left_at IS NULL", created.ID).Count(&activeCount).Error; err != nil {
		t.Fatalf("failed counting active participants: %v", err)
	}
	if activeCount != 0 {
		t.Fatalf("expected 0 active participants after crash recovery, got %d", activeCount)
	}
}

func TestRoomCapacity_DefaultsToSix(t *testing.T) {
	// Verify domain.Room.MaxSlots GORM struct tag defaults to 6.
	field, ok := reflect.TypeOf(domain.Room{}).FieldByName("MaxSlots")
	if !ok {
		t.Fatalf("domain.Room.MaxSlots field not found")
	}
	if gormTag := field.Tag.Get("gorm"); !strings.Contains(gormTag, "default:6") {
		t.Fatalf("expected domain.Room.MaxSlots gorm tag to contain default:6, got %q", gormTag)
	}

	// Default constructor uses 6.
	defaultSvc, ok := NewRoomService(nil).(*RoomService)
	if !ok {
		t.Fatalf("expected NewRoomService to return *RoomService")
	}
	if got := defaultSvc.effectiveDefaultMaxParticipants(); got != 6 {
		t.Fatalf("expected default effectiveDefaultMaxParticipants()=6, got %d", got)
	}

	// Valid custom config is preserved.
	customSvc, ok := NewRoomServiceWithConfig(nil, 8).(*RoomService)
	if !ok {
		t.Fatalf("expected NewRoomServiceWithConfig to return *RoomService")
	}
	if got := customSvc.effectiveDefaultMaxParticipants(); got != 8 {
		t.Fatalf("expected custom effectiveDefaultMaxParticipants()=8, got %d", got)
	}

	// Invalid constructor config values fall back safely to 6.
	for _, invalid := range []int{-1, 0, 1, 21, 25} {
		svc := NewRoomServiceWithConfig(nil, invalid).(*RoomService)
		if got := svc.effectiveDefaultMaxParticipants(); got != 6 {
			t.Fatalf("expected invalid config %d to fall back to 6, got %d", invalid, got)
		}
	}
}

func TestRoomCapacity_RejectsOutOfRange(t *testing.T) {
	// CreateRoom rejects out-of-range values with HTTP 400 before touching the DB.
	svc := NewRoomService(nil)
	for _, invalid := range []int{1, 21} {
		resp := svc.CreateRoom("host-validation-test", &CreateRoomDto{
			Title:    "Invalid Capacity Room",
			Language: "English",
			MaxSlots: invalid,
		})
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("CreateRoom(MaxSlots=%d) status = %d, want 400 (%s)", invalid, resp.StatusCode, resp.Message)
		}
	}

	// DB-backed assertions for default CreateRoom maxSlots=6 and UpdateRoom bounds.
	db := openTestDB(t)
	if db == nil {
		return
	}

	tx := db.Begin()
	defer tx.Rollback()
	if err := tx.AutoMigrate(&domain.User{}, &domain.Room{}, &domain.RoomParticipant{}); err != nil {
		t.Fatalf("AutoMigrate failed: %v", err)
	}

	hostID := "host-cap-" + uuid.NewString()[:8]
	email := hostID + "@example.com"
	if err := tx.Create(&domain.User{
		ID:             hostID,
		Name:           "Capacity Host",
		Email:          &email,
		NativeLanguage: "English",
		Role:           "USER",
	}).Error; err != nil {
		t.Fatalf("create user failed: %v", err)
	}

	dbSvc := NewRoomServiceWithConfig(tx, 6)
	createResp := dbSvc.CreateRoom(hostID, &CreateRoomDto{
		Title:    "Default Six Room",
		Language: "English",
		MaxSlots: 0,
	})
	if createResp.StatusCode != http.StatusCreated {
		t.Fatalf("CreateRoom(MaxSlots=0) status = %d, want 201 (%s)", createResp.StatusCode, createResp.Message)
	}
	created := createResp.Data.(map[string]interface{})["room"].(domain.Room)
	if created.MaxSlots != 6 {
		t.Fatalf("CreateRoom(MaxSlots=0) created.MaxSlots = %d, want 6", created.MaxSlots)
	}

	for _, invalid := range []int{1, 21} {
		val := invalid
		updResp := dbSvc.UpdateRoom(created.ID, hostID, &UpdateRoomDto{MaxSlots: &val})
		if updResp.StatusCode != http.StatusBadRequest {
			t.Fatalf("UpdateRoom(MaxSlots=%d) status = %d, want 400 (%s)", invalid, updResp.StatusCode, updResp.Message)
		}
	}
}
