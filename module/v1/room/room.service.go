package room

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strings"
	"time"

	"nimble-voice-backend/domain"
	"nimble-voice-backend/internal/contracts"
	"nimble-voice-backend/utils/httpx"

	"github.com/google/uuid"
	"gorm.io/datatypes"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Explicit sentinel errors for deterministic HTTP status and ack error mapping.
var (
	errRoomNotFound    = errors.New("room not found or has ended")
	errRoomLocked      = errors.New("room is locked by the host")
	errRoomFull        = errors.New("room is currently full")
	errRoomPassword    = errors.New("incorrect room password")
	errForbiddenHost   = errors.New("only the room host can perform this action")
	errTargetNotMember = errors.New("target user is not an active room member")
)

type RoomServiceInterface interface {
	CreateRoom(hostID string, dto *CreateRoomDto) httpx.APIResponse
	GetRoomList(query *RoomQuery) httpx.APIResponse
	GetRoomByID(roomID string) httpx.APIResponse
	UpdateRoom(roomID, hostID string, dto *UpdateRoomDto) httpx.APIResponse
	DeleteRoom(roomID, hostID string) httpx.APIResponse
	JoinRoom(roomID, userID string, dto *JoinRoomDto) httpx.APIResponse
	LeaveRoom(roomID, userID string) httpx.APIResponse
}

type RoomService struct {
	db                     *gorm.DB
	broadcaster            contracts.RoomBroadcaster
	defaultMaxParticipants int
}

var _ contracts.RoomLifecycleStore = (*RoomService)(nil)

func (s *RoomService) effectiveDefaultMaxParticipants() int {
	if s.defaultMaxParticipants >= 2 && s.defaultMaxParticipants <= 20 {
		return s.defaultMaxParticipants
	}
	return 6
}

func NewRoomService(db *gorm.DB) RoomServiceInterface {
	return &RoomService{db: db, defaultMaxParticipants: 6}
}

// NewRoomServiceWithConfig creates a RoomService with a configurable default max participants (clamped to [2, 20], fallback 6).
func NewRoomServiceWithConfig(db *gorm.DB, defaultMaxParticipants int) RoomServiceInterface {
	s := &RoomService{db: db, defaultMaxParticipants: 6}
	if defaultMaxParticipants >= 2 && defaultMaxParticipants <= 20 {
		s.defaultMaxParticipants = defaultMaxParticipants
	}
	return s
}

// NewRoomServiceWithBroadcaster creates a RoomService wired to an optional RoomBroadcaster.
func NewRoomServiceWithBroadcaster(db *gorm.DB, broadcaster contracts.RoomBroadcaster) *RoomService {
	return &RoomService{db: db, broadcaster: broadcaster, defaultMaxParticipants: 6}
}

// NewLifecycleStore constructs a contracts.RoomLifecycleStore backed by PostgreSQL.
func NewLifecycleStore(db *gorm.DB, broadcaster contracts.RoomBroadcaster) contracts.RoomLifecycleStore {
	return &RoomService{db: db, broadcaster: broadcaster, defaultMaxParticipants: 6}
}

// SetBroadcaster attaches a RoomBroadcaster to emit canonical lobby/room events after DB commits.
func (s *RoomService) SetBroadcaster(broadcaster contracts.RoomBroadcaster) {
	s.broadcaster = broadcaster
}

func roomTagsSlice(raw datatypes.JSON) []string {
	if len(raw) == 0 {
		return []string{}
	}
	var tags []string
	if err := json.Unmarshal(raw, &tags); err != nil || tags == nil {
		return []string{}
	}
	return tags
}

func toUserSummaryDTO(u domain.User) contracts.UserSummaryDTO {
	portfolio := make(map[string]string)
	if len(u.CEFRPortfolio) > 0 {
		_ = json.Unmarshal(u.CEFRPortfolio, &portfolio)
	}
	return contracts.NewUserSummaryDTO(contracts.UserSummaryDTO{
		ID:               u.ID,
		Name:             u.Name,
		AvatarURL:        u.AvatarURL,
		Location:         u.Location,
		NativeLanguage:   u.NativeLanguage,
		LearningLanguage: u.LearningLanguage,
		IsVerified:       u.IsVerified,
		IsGuest:          u.Email == nil || *u.Email == "",
		CEFRPortfolio:    portfolio,
		Karma:            u.Karma,
		HoursSpoken:      u.HoursSpoken,
		Streak:           u.Streak,
	})
}

// NewUserSummaryLookup returns a DB-backed lookup function for resolving full UserSummaryDTOs
// (real name, avatar, location, languages, CEFR portfolio) during Socket.IO room joins.
func NewUserSummaryLookup(db *gorm.DB) func(userID string) *contracts.UserSummaryDTO {
	if db == nil {
		return nil
	}
	return func(userID string) *contracts.UserSummaryDTO {
		if userID == "" {
			return nil
		}
		var u domain.User
		if err := db.Where("id = ?", userID).First(&u).Error; err != nil {
			return nil
		}
		summary := toUserSummaryDTO(u)
		return &summary
	}
}

func toRoomSummaryDTO(room *domain.Room) contracts.RoomSummaryDTO {
	return contracts.NewRoomSummaryDTO(contracts.RoomSummaryDTO{
		ID:                 room.ID,
		Title:              room.Title,
		Topic:              room.Topic,
		Language:           room.Language,
		Flag:               room.Flag,
		CEFRLevel:          room.CEFRLevel,
		LevelLabel:         room.LevelLabel,
		MaxSlots:           room.MaxSlots,
		CurrentSlots:       room.CurrentSlots,
		Tags:               roomTagsSlice(room.Tags),
		Status:             room.Status,
		StartedAt:          room.StartedAt.UTC().Format(time.RFC3339Nano),
		HasFreeSeats:       room.HasFreeSeats,
		IsBeginnerFriendly: room.IsBeginnerFriendly,
		HasNativeSpeaker:   room.HasNativeSpeaker,
		IsLive:             room.IsLive,
		IsLocked:           room.IsLocked,
		Version:            room.Version,
		Host:               toUserSummaryDTO(room.Host),
	})
}

func joinRoomErrorResponse(err error) httpx.APIResponse {
	switch {
	case errors.Is(err, errRoomNotFound):
		return httpx.SendData(http.StatusNotFound, "Room not found or has ended")
	case errors.Is(err, errRoomLocked):
		return httpx.SendData(http.StatusLocked, "Room is locked by the host")
	case errors.Is(err, errRoomFull):
		return httpx.SendData(http.StatusConflict, "Room is currently full")
	case errors.Is(err, errRoomPassword):
		return httpx.SendData(http.StatusBadRequest, "Incorrect room password")
	default:
		return httpx.InternalError("room.join", err, "Failed to join room")
	}
}

func getLanguageFlag(lang string) string {
	switch strings.ToLower(lang) {
	case "english":
		return "🇬🇧"
	case "spanish":
		return "🇪🇸"
	case "french":
		return "🇫🇷"
	case "german":
		return "🇩🇪"
	case "japanese":
		return "🇯🇵"
	case "chinese":
		return "🇨🇳"
	case "italian":
		return "🇮🇹"
	case "portuguese":
		return "🇧🇷"
	case "korean":
		return "🇰🇷"
	default:
		return "🌐"
	}
}

func (s *RoomService) CreateRoom(hostID string, dto *CreateRoomDto) httpx.APIResponse {
	maxSlots := s.effectiveDefaultMaxParticipants()
	if dto.MaxSlots != 0 {
		if dto.MaxSlots < 2 || dto.MaxSlots > 20 {
			return httpx.SendData(http.StatusBadRequest, "max_slots must be between 2 and 20")
		}
		maxSlots = dto.MaxSlots
	}

	cefrLevel := "B1"
	if dto.CEFRLevel != "" {
		cefrLevel = dto.CEFRLevel
	}

	levelLabel := dto.LevelLabel
	if levelLabel == "" {
		levelLabel = fmt.Sprintf("Intermediate %s", cefrLevel)
	}

	topic := dto.Topic
	if topic == "" && dto.TopicTag != "" {
		topic = dto.TopicTag
	} else if topic == "" {
		topic = "Casual Conversation"
	}

	isBeginner := true
	if dto.IsBeginnerFriendly != nil {
		isBeginner = *dto.IsBeginnerFriendly
	}

	tagsList := dto.Tags
	if len(tagsList) == 0 {
		if dto.TopicTag != "" {
			tagsList = []string{dto.TopicTag}
		} else {
			tagsList = []string{"General", "Casual & Life"}
		}
	}
	tagsBytes, _ := json.Marshal(tagsList)

	room := domain.Room{
		Title:              dto.Title,
		Topic:              topic,
		Language:           dto.Language,
		Flag:               getLanguageFlag(dto.Language),
		CEFRLevel:          cefrLevel,
		LevelLabel:         levelLabel,
		MaxSlots:           maxSlots,
		CurrentSlots:       1,
		TopicTag:           dto.TopicTag,
		Tags:               datatypes.JSON(tagsBytes),
		Status:             "LIVE",
		Version:            1,
		IsLocked:           false,
		IsBeginnerFriendly: isBeginner,
		HasFreeSeats:       maxSlots > 1,
		HasNativeSpeaker:   false,
		IsLive:             true,
		HostID:             hostID,
		CurrentHostID:      hostID,
		RoomKey:            dto.RoomKey,
		StartedAt:          time.Now().UTC(),
	}

	// ACID Transaction: Create room and enroll host as first participant
	err := s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&room).Error; err != nil {
			return err
		}

		hostParticipant := domain.RoomParticipant{
			RoomID:     room.ID,
			UserID:     hostID,
			Role:       "host",
			IsHost:     true,
			IsMuted:    false,
			IsDeafened: false,
			HandRaised: false,
			JoinedAt:   room.CreatedAt,
		}
		return tx.Create(&hostParticipant).Error
	})

	if err != nil {
		return httpx.InternalError("room.create", err, "Failed to create voice room")
	}

	// Preload Host & Participants
	s.db.Preload("Host").Preload("Participants.User").Where("id = ?", room.ID).First(&room)

	if s.broadcaster != nil {
		s.broadcaster.BroadcastLobbyEvent(
			contracts.EventLobbyRoomCreated,
			room.ID,
			room.Version,
			toRoomSummaryDTO(&room),
		)
	}

	return httpx.SendData(http.StatusCreated, "Voice room created successfully", map[string]interface{}{
		"success": true,
		"room":    room,
	})
}

func (s *RoomService) GetRoomList(query *RoomQuery) httpx.APIResponse {
	page := query.Page
	if page < 1 {
		page = 1
	}
	limit := query.Limit
	if limit < 1 || limit > 50 {
		limit = 20
	}
	offset := (page - 1) * limit

	dbQuery := s.db.Model(&domain.Room{}).Where("status != ?", "ENDED")

	// Language filter
	if query.Lang != "" && strings.ToLower(query.Lang) != "all" {
		dbQuery = dbQuery.Where("LOWER(language) = ?", strings.ToLower(query.Lang))
	}

	// Search query in title or topic
	if query.Query != "" {
		searchTerm := "%" + strings.ToLower(query.Query) + "%"
		dbQuery = dbQuery.Where("(LOWER(title) LIKE ? OR LOWER(topic) LIKE ? OR LOWER(topic_tag) LIKE ?)", searchTerm, searchTerm, searchTerm)
	}

	// Quick filter
	switch strings.ToLower(query.Filter) {
	case "free-seats":
		dbQuery = dbQuery.Where("current_slots < max_slots")
	case "beginner":
		dbQuery = dbQuery.Where("is_beginner_friendly = true")
	case "native":
		dbQuery = dbQuery.Where("has_native_speaker = true")
	case "active":
		dbQuery = dbQuery.Where("status = 'LIVE'")
	}

	var total int64
	dbQuery.Count(&total)

	var rooms []domain.Room
	err := dbQuery.Preload("Host").
		Preload("Participants", "left_at IS NULL").
		Preload("Participants.User").
		Order("created_at DESC").
		Limit(limit).
		Offset(offset).
		Find(&rooms).Error

	if err != nil {
		return httpx.InternalError("room.list", err, "Failed to fetch voice rooms")
	}

	totalPages := int(math.Ceil(float64(total) / float64(limit)))
	if totalPages == 0 {
		totalPages = 1
	}

	return httpx.SendData(http.StatusOK, "Voice rooms retrieved successfully", RoomListResponse{
		Rooms: rooms,
		Pagination: PaginationMeta{
			Total:      total,
			Page:       page,
			Limit:      limit,
			TotalPages: totalPages,
		},
	})
}

func (s *RoomService) GetRoomByID(roomID string) httpx.APIResponse {
	var room domain.Room
	err := s.db.Preload("Host").
		Preload("Participants", "left_at IS NULL").
		Preload("Participants.User").
		Where("id = ?", roomID).
		First(&room).Error

	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return httpx.SendData(http.StatusNotFound, "Room not found or has ended")
		}
		return httpx.InternalError("room.get", err, "Failed to retrieve room details")
	}

	return httpx.SendData(http.StatusOK, "Room details retrieved successfully", room)
}

func (s *RoomService) UpdateRoom(roomID, hostID string, dto *UpdateRoomDto) httpx.APIResponse {
	var room domain.Room
	if err := s.db.Where("id = ?", roomID).First(&room).Error; err != nil {
		return httpx.SendData(http.StatusNotFound, "Room not found")
	}

	if room.HostID != hostID {
		return httpx.SendData(http.StatusForbidden, "Only the host can modify room properties")
	}

	updates := make(map[string]interface{})
	if dto.Title != nil && *dto.Title != "" {
		updates["title"] = *dto.Title
	}
	if dto.Topic != nil && *dto.Topic != "" {
		updates["topic"] = *dto.Topic
	}
	if dto.Status != nil && *dto.Status != "" {
		updates["status"] = *dto.Status
		if *dto.Status == "ENDED" {
			updates["is_live"] = false
		}
	}
	if dto.MaxSlots != nil {
		if *dto.MaxSlots < 2 || *dto.MaxSlots > 20 {
			return httpx.SendData(http.StatusBadRequest, "max_slots must be between 2 and 20")
		}
		updates["max_slots"] = *dto.MaxSlots
		updates["has_free_seats"] = room.CurrentSlots < *dto.MaxSlots
	}

	if len(updates) > 0 {
		if err := s.db.Model(&room).Updates(updates).Error; err != nil {
			return httpx.InternalError("room.update", err, "Failed to update room")
		}
	}

	s.db.Preload("Host").Preload("Participants", "left_at IS NULL").Where("id = ?", roomID).First(&room)
	return httpx.SendData(http.StatusOK, "Room updated successfully", room)
}

func (s *RoomService) DeleteRoom(roomID, hostID string) httpx.APIResponse {
	var nextVer int64
	now := time.Now().UTC()
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var room domain.Room
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ?", roomID).
			First(&room).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return errRoomNotFound
			}
			return err
		}

		if room.HostID != hostID {
			return errForbiddenHost
		}

		nextVer = room.Version + 1
		// Mark room ended
		if err := tx.Model(&room).Updates(map[string]interface{}{
			"status":         "ENDED",
			"is_live":        false,
			"current_slots":  0,
			"has_free_seats": false,
			"version":        nextVer,
		}).Error; err != nil {
			return err
		}

		// Mark all remaining participants as left
		return tx.Model(&domain.RoomParticipant{}).
			Where("room_id = ? AND left_at IS NULL", roomID).
			Update("left_at", now).Error
	})

	if err != nil {
		if errors.Is(err, errRoomNotFound) {
			return httpx.SendData(http.StatusNotFound, "Room not found")
		}
		if errors.Is(err, errForbiddenHost) {
			return httpx.SendData(http.StatusForbidden, "Only the room host can close this room")
		}
		return httpx.InternalError("room.delete", err, "Failed to close room")
	}

	if s.broadcaster != nil {
		payload := contracts.RoomDeletedDTO{
			RoomID: roomID,
			Reason: "host_closed",
		}
		s.broadcaster.BroadcastRoomEvent(roomID, contracts.EventRoomDeleted, nextVer, payload)
		s.broadcaster.BroadcastLobbyEvent(contracts.EventLobbyRoomDeleted, roomID, nextVer, payload)
	}

	return httpx.SendData(http.StatusOK, "Room closed successfully", map[string]interface{}{
		"success": true,
		"message": "Room closed successfully",
	})
}

func (s *RoomService) JoinRoom(roomID, userID string, dto *JoinRoomDto) httpx.APIResponse {
	var room domain.Room
	var joined bool
	peerToken := "sig_tok_" + strings.ReplaceAll(uuid.New().String(), "-", "")[:16]

	err := s.db.Transaction(func(tx *gorm.DB) error {
		// ACID Row lock on room record to prevent exceeding max capacity
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ? AND status != 'ENDED'", roomID).
			First(&room).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return errRoomNotFound
			}
			return err
		}

		// Reject join if host locked the room (HTTP 423 Locked)
		if room.IsLocked && room.HostID != userID {
			return errRoomLocked
		}

		// Check private key if configured (HTTP 400 Bad Request)
		if room.RoomKey != nil && *room.RoomKey != "" {
			if dto == nil || dto.Password == nil || *dto.Password != *room.RoomKey {
				return errRoomPassword
			}
		}

		// Count active participants
		var currentCount int64
		if err := tx.Model(&domain.RoomParticipant{}).
			Where("room_id = ? AND left_at IS NULL", roomID).
			Count(&currentCount).Error; err != nil {
			return err
		}

		// Check if user is already an active participant (idempotent join)
		var existing domain.RoomParticipant
		err := tx.Where("room_id = ? AND user_id = ?", roomID, userID).First(&existing).Error
		if err == nil && existing.LeftAt == nil {
			return nil
		}

		if currentCount >= int64(room.MaxSlots) {
			return errRoomFull
		}

		isOriginalHost := room.HostID == userID
		if errors.Is(err, gorm.ErrRecordNotFound) {
			role := "listener"
			if isOriginalHost {
				role = "host"
			}
			newParticipant := domain.RoomParticipant{
				RoomID:     roomID,
				UserID:     userID,
				Role:       role,
				IsHost:     isOriginalHost,
				IsMuted:    true,
				IsDeafened: false,
				HandRaised: false,
				JoinedAt:   time.Now().UTC(),
			}
			if err := tx.Create(&newParticipant).Error; err != nil {
				return err
			}
		} else if err == nil {
			role := existing.Role
			if isOriginalHost {
				role = "host"
			}
			if err := tx.Model(&existing).Updates(map[string]interface{}{
				"left_at":     nil,
				"role":        role,
				"is_host":     isOriginalHost,
				"is_muted":    true,
				"is_deafened": false,
				"hand_raised": false,
				"joined_at":   time.Now().UTC(),
			}).Error; err != nil {
				return err
			}
		} else {
			return err
		}

		// Original host reclaim: demote acting host and restore current_host_id to original hostId
		roomUpdates := map[string]interface{}{
			"version":        room.Version + 1,
			"current_slots":  int(currentCount) + 1,
			"has_free_seats": (int(currentCount)+1) < room.MaxSlots && !room.IsLocked,
		}
		if isOriginalHost {
			if err := tx.Model(&domain.RoomParticipant{}).
				Where("room_id = ? AND user_id != ? AND is_host = ?", roomID, userID, true).
				Update("is_host", false).Error; err != nil {
				return err
			}
			roomUpdates["current_host_id"] = userID
		}

		joined = true
		return tx.Model(&room).Updates(roomUpdates).Error
	})

	if err != nil {
		return joinRoomErrorResponse(err)
	}

	s.db.Where("id = ?", roomID).First(&room)

	if joined && s.broadcaster != nil {
		s.broadcaster.BroadcastLobbyEvent(contracts.EventLobbyRoomUpdated, room.ID, room.Version, contracts.RoomLobbyUpdateDTO{
			RoomID:       room.ID,
			CurrentSlots: room.CurrentSlots,
			MaxSlots:     room.MaxSlots,
			HasFreeSeats: room.HasFreeSeats,
			Status:       room.Status,
			IsLocked:     room.IsLocked,
			HostID:       room.HostID,
		})
	}

	return httpx.SendData(http.StatusOK, "Joined room successfully", JoinRoomResponse{
		Success:      true,
		RoomID:       room.ID,
		PeerToken:    peerToken,
		CurrentSlots: room.CurrentSlots,
		MaxSlots:     room.MaxSlots,
	})
}

func isEffectiveHost(room *domain.Room, userID string) bool {
	if room == nil || strings.TrimSpace(userID) == "" {
		return false
	}
	if room.HostID == userID {
		return true
	}
	return room.CurrentHostID != "" && room.CurrentHostID == userID
}

func (s *RoomService) leaveParticipantTx(tx *gorm.DB, roomID, userID, reason, requireHostActor string) (contracts.LeaveRoomResult, error) {
	var res contracts.LeaveRoomResult

	var room domain.Room
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("id = ?", roomID).
		First(&room).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return res, nil
		}
		return res, err
	}

	if requireHostActor != "" && !isEffectiveHost(&room, requireHostActor) {
		return res, errForbiddenHost
	}

	var participant domain.RoomParticipant
	if err := tx.Where("room_id = ? AND user_id = ? AND left_at IS NULL", roomID, userID).
		First(&participant).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			// Idempotent leave: if no active participants remain and room is still live, end it and broadcast deletion.
			var remaining int64
			if countErr := tx.Model(&domain.RoomParticipant{}).
				Where("room_id = ? AND left_at IS NULL", roomID).
				Count(&remaining).Error; countErr == nil && remaining == 0 && room.Status != "ENDED" {
				nextVer := room.Version + 1
				if updErr := tx.Model(&room).Updates(map[string]interface{}{
					"version":        nextVer,
					"current_slots":  0,
					"has_free_seats": false,
					"status":         "ENDED",
					"is_live":        false,
				}).Error; updErr == nil {
					res = contracts.LeaveRoomResult{
						WasMember:      true,
						RoomEnded:      true,
						RemainingSlots: 0,
						MaxSlots:       room.MaxSlots,
						IsLocked:       room.IsLocked,
						Version:        nextVer,
					}
				}
			}
			return res, nil
		}
		return res, err
	}

	now := time.Now().UTC()
	if err := tx.Model(&participant).Update("left_at", now).Error; err != nil {
		return res, err
	}

	var remaining int64
	if err := tx.Model(&domain.RoomParticipant{}).
		Where("room_id = ? AND left_at IS NULL", roomID).
		Count(&remaining).Error; err != nil {
		return res, err
	}

	nextVer := room.Version + 1
	updates := map[string]interface{}{
		"version":        nextVer,
		"current_slots":  int(remaining),
		"has_free_seats": int(remaining) < room.MaxSlots && !room.IsLocked,
	}

	res = contracts.LeaveRoomResult{
		WasMember:      true,
		RemainingSlots: int(remaining),
		MaxSlots:       room.MaxSlots,
		IsLocked:       room.IsLocked,
		Version:        nextVer,
	}

	if remaining == 0 {
		updates["status"] = "ENDED"
		updates["is_live"] = false
		updates["has_free_seats"] = false
		res.RoomEnded = true
	} else if participant.IsHost || room.CurrentHostID == userID || (room.CurrentHostID == "" && room.HostID == userID) {
		var nextHost domain.RoomParticipant
		if err := tx.Where("room_id = ? AND left_at IS NULL", roomID).
			Order("joined_at ASC, id ASC").
			First(&nextHost).Error; err == nil {
			// Keep room.HostID reserved as the original host; only promote acting host via current_host_id.
			updates["current_host_id"] = nextHost.UserID
			if err := tx.Model(&participant).Update("is_host", false).Error; err != nil {
				return res, err
			}
			if err := tx.Model(&nextHost).Update("is_host", true).Error; err != nil {
				return res, err
			}
			res.HostChanged = true
			res.PreviousHostID = userID
			res.NewHostID = nextHost.UserID
		}
	}

	if err := tx.Model(&room).Updates(updates).Error; err != nil {
		return res, err
	}
	_ = reason
	return res, nil
}

// LeaveParticipant atomically removes a participant, auto-transfers host or ends the room when empty,
// and increments rooms.version.
func (s *RoomService) LeaveParticipant(roomID, userID, reason string) (contracts.LeaveRoomResult, error) {
	var res contracts.LeaveRoomResult
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var txErr error
		res, txErr = s.leaveParticipantTx(tx, roomID, userID, reason, "")
		return txErr
	})
	return res, err
}

// KickParticipant verifies host ownership in PostgreSQL before delegating removal to leaveParticipantTx.
func (s *RoomService) KickParticipant(roomID, actorUserID, targetUserID, reason string) (contracts.LeaveRoomResult, error) {
	if strings.TrimSpace(reason) == "" {
		reason = "kicked"
	}
	var res contracts.LeaveRoomResult
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var txErr error
		res, txErr = s.leaveParticipantTx(tx, roomID, targetUserID, reason, actorUserID)
		return txErr
	})
	return res, err
}

// TransferHost verifies actor ownership and target active membership before atomically reassigning host_id.
func (s *RoomService) TransferHost(roomID, actorUserID, newHostID string) (int64, string, error) {
	var (
		nextVer    int64
		prevHostID string
	)
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var room domain.Room
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ? AND status != 'ENDED'", roomID).
			First(&room).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return errRoomNotFound
			}
			return err
		}

		if room.HostID != actorUserID {
			return errForbiddenHost
		}

		var target domain.RoomParticipant
		if err := tx.Where("room_id = ? AND user_id = ? AND left_at IS NULL", roomID, newHostID).
			First(&target).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return errTargetNotMember
			}
			return err
		}

		prevHostID = room.CurrentHostID
		if prevHostID == "" {
			prevHostID = room.HostID
		}
		nextVer = room.Version + 1

		if err := tx.Model(&domain.RoomParticipant{}).
			Where("room_id = ? AND is_host = ? AND left_at IS NULL", roomID, true).
			Update("is_host", false).Error; err != nil {
			return err
		}
		if err := tx.Model(&target).Update("is_host", true).Error; err != nil {
			return err
		}
		return tx.Model(&room).Updates(map[string]interface{}{
			"host_id":         newHostID,
			"current_host_id": newHostID,
			"version":         nextVer,
		}).Error
	})
	return nextVer, prevHostID, err
}

// SetRoomLocked verifies actor ownership and persists room lock state with monotonic version bump.
func (s *RoomService) SetRoomLocked(roomID, actorUserID string, isLocked bool) (int64, int, int, error) {
	var (
		nextVer      int64
		maxSlots     int
		currentSlots int
	)
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var room domain.Room
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ? AND status != 'ENDED'", roomID).
			First(&room).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return errRoomNotFound
			}
			return err
		}

		if !isEffectiveHost(&room, actorUserID) {
			return errForbiddenHost
		}

		nextVer = room.Version + 1
		maxSlots = room.MaxSlots
		currentSlots = room.CurrentSlots
		hasFreeSeats := !isLocked && currentSlots < maxSlots

		return tx.Model(&room).Updates(map[string]interface{}{
			"is_locked":      isLocked,
			"has_free_seats": hasFreeSeats,
			"version":        nextVer,
		}).Error
	})
	return nextVer, maxSlots, currentSlots, err
}

// RunStartupCrashRecovery closes orphaned active participants and marks stale LIVE rooms as ENDED.
func (s *RoomService) RunStartupCrashRecovery() (int64, int64, error) {
	now := time.Now().UTC()
	var closedParticipants int64
	var endedRooms int64

	err := s.db.Transaction(func(tx *gorm.DB) error {
		pRes := tx.Model(&domain.RoomParticipant{}).
			Where("left_at IS NULL").
			Update("left_at", now)
		if pRes.Error != nil {
			return pRes.Error
		}
		closedParticipants = pRes.RowsAffected

		rRes := tx.Model(&domain.Room{}).
			Where("status = ?", "LIVE").
			Updates(map[string]interface{}{
				"status":         "ENDED",
				"is_live":        false,
				"current_slots":  0,
				"has_free_seats": false,
			})
		if rRes.Error != nil {
			return rRes.Error
		}
		endedRooms = rRes.RowsAffected
		return nil
	})

	return closedParticipants, endedRooms, err
}

func (s *RoomService) LeaveRoom(roomID, userID string) httpx.APIResponse {
	res, err := s.LeaveParticipant(roomID, userID, "left")
	if err != nil {
		return httpx.InternalError("room.leave", err, "Failed to leave room")
	}

	if res.WasMember && s.broadcaster != nil {
		now := time.Now().UTC().Format(time.RFC3339Nano)
		s.broadcaster.BroadcastRoomEvent(roomID, contracts.EventRoomMemberLeft, res.Version, contracts.RoomMemberLeftDTO{
			RoomID: roomID,
			UserID: userID,
			Reason: "left",
			LeftAt: now,
		})
		if res.HostChanged && res.NewHostID != "" {
			s.broadcaster.BroadcastRoomEvent(roomID, contracts.EventRoomHostChanged, res.Version, contracts.RoomHostChangedDTO{
				RoomID:         roomID,
				PreviousHostID: res.PreviousHostID,
				NewHostID:      res.NewHostID,
			})
		}
		if res.RoomEnded {
			deleted := contracts.RoomDeletedDTO{
				RoomID: roomID,
				Reason: "empty",
			}
			s.broadcaster.BroadcastRoomEvent(roomID, contracts.EventRoomDeleted, res.Version, deleted)
			s.broadcaster.BroadcastLobbyEvent(contracts.EventLobbyRoomDeleted, roomID, res.Version, deleted)
		} else {
			s.broadcaster.BroadcastLobbyEvent(contracts.EventLobbyRoomUpdated, roomID, res.Version, contracts.RoomLobbyUpdateDTO{
				RoomID:       roomID,
				CurrentSlots: res.RemainingSlots,
				MaxSlots:     res.MaxSlots,
				HasFreeSeats: res.RemainingSlots < res.MaxSlots && !res.IsLocked,
				Status:       "LIVE",
				IsLocked:     res.IsLocked,
				HostID:       res.NewHostID,
			})
		}
	}

	return httpx.SendData(http.StatusOK, "Left room successfully", LeaveRoomResponse{
		Success:        true,
		RoomID:         roomID,
		RemainingSlots: res.RemainingSlots,
	})
}

// Authorizer implements contracts.RoomAuthorizer backed by PostgreSQL room and participant records.
type Authorizer struct {
	db *gorm.DB
}

var _ contracts.RoomAuthorizer = (*Authorizer)(nil)

// NewAuthorizer constructs a contracts.RoomAuthorizer for room host and membership verification.
func NewAuthorizer(db *gorm.DB) contracts.RoomAuthorizer {
	return &Authorizer{db: db}
}

func (a *Authorizer) IsRoomHost(roomID, userID string) (bool, error) {
	if a == nil || a.db == nil || strings.TrimSpace(roomID) == "" || strings.TrimSpace(userID) == "" {
		return false, nil
	}
	var room domain.Room
	if err := a.db.Select("host_id, current_host_id").Where("id = ?", roomID).First(&room).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return false, nil
		}
		return false, err
	}
	return isEffectiveHost(&room, userID), nil
}

func (a *Authorizer) IsRoomMember(roomID, userID string) (bool, error) {
	if a == nil || a.db == nil || strings.TrimSpace(roomID) == "" || strings.TrimSpace(userID) == "" {
		return false, nil
	}
	var count int64
	if err := a.db.Model(&domain.RoomParticipant{}).
		Where("room_id = ? AND user_id = ? AND left_at IS NULL", roomID, userID).
		Count(&count).Error; err != nil {
		return false, err
	}
	return count > 0, nil
}

// GetRoomJoinMetadata returns room capacity and lock state for Socket.IO CmdRoomJoin enforcement.
func (a *Authorizer) GetRoomJoinMetadata(roomID string) (maxSlots int, isLocked bool, exists bool, err error) {
	if a == nil || a.db == nil || strings.TrimSpace(roomID) == "" {
		return 0, false, false, nil
	}
	var room domain.Room
	if err := a.db.Select("max_slots, is_locked, status").Where("id = ?", roomID).First(&room).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return 0, false, false, nil
		}
		return 0, false, false, err
	}
	if room.Status == "ENDED" {
		return 0, false, false, nil
	}
	return room.MaxSlots, room.IsLocked, true, nil
}

