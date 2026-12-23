package contracts

// RoomBroadcaster decouples domain/HTTP services from the Socket.IO server transport.
type RoomBroadcaster interface {
	BroadcastRoomEvent(roomID, event string, version int64, data any)
	BroadcastLobbyEvent(event, roomID string, version int64, data any)
}

// RoomAuthorizer provides authoritative room membership and host ownership checks.
type RoomAuthorizer interface {
	IsRoomHost(roomID, userID string) (bool, error)
	IsRoomMember(roomID, userID string) (bool, error)
}

// LeaveRoomResult carries the authoritative post-leave DB state for socket reconciliation.
type LeaveRoomResult struct {
	WasMember      bool
	RemainingSlots int
	MaxSlots       int
	RoomEnded      bool
	IsLocked       bool
	Version        int64
	HostChanged    bool
	PreviousHostID string
	NewHostID      string
}

// RoomLifecycleStore exposes transactional DB lifecycle operations to SocketServer
// without introducing a circular package dependency between server and room.
type RoomLifecycleStore interface {
	LeaveParticipant(roomID, userID, reason string) (LeaveRoomResult, error)
	KickParticipant(roomID, actorUserID, targetUserID, reason string) (LeaveRoomResult, error)
	TransferHost(roomID, actorUserID, newHostID string) (version int64, prevHostID string, err error)
	SetRoomLocked(roomID, actorUserID string, isLocked bool) (version int64, maxSlots int, currentSlots int, err error)
	RunStartupCrashRecovery() (closedParticipants int64, endedRooms int64, err error)
}
