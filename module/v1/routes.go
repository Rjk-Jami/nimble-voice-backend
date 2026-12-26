package route_v1

import (
	"nimble-voice-backend/config"
	"nimble-voice-backend/internal/contracts"
	"nimble-voice-backend/module/v1/auth"
	"nimble-voice-backend/module/v1/chat"
	"nimble-voice-backend/module/v1/room"
	"nimble-voice-backend/module/v1/stats"
	"nimble-voice-backend/module/v1/topic"
	"nimble-voice-backend/module/v1/user"
	"nimble-voice-backend/module/v1/webrtc"
	"nimble-voice-backend/server"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func RegisterV1Routes(router *gin.RouterGroup, cfg *config.Config, db *gorm.DB, sockServer ...*server.SocketServer) {
	// Auth: /auth/guest, /auth/session, /auth/profile, /auth/register, /auth/login, /auth/google, /auth/refresh, /auth/logout
	auth.AuthModule(router.Group("/auth"), db, cfg)

	// Broadcaster for realtime lobby/room/chat events (avoid typed-nil contracts.RoomBroadcaster trap)
	var broadcasters []contracts.RoomBroadcaster
	var roomBroadcaster contracts.RoomBroadcaster
	if len(sockServer) > 0 && sockServer[0] != nil {
		broadcasters = []contracts.RoomBroadcaster{sockServer[0]}
		roomBroadcaster = sockServer[0]
	}

	// Rooms: /rooms (CRUD, join, leave)
	defaultMax := 6
	if cfg != nil && cfg.RoomDefaultMaxParticipants >= 2 && cfg.RoomDefaultMaxParticipants <= 20 {
		defaultMax = cfg.RoomDefaultMaxParticipants
	}
	room.RoomModuleWithBroadcaster(router.Group("/rooms"), db, defaultMax, roomBroadcaster)
	room.RoomModuleWithBroadcaster(router.Group("/room"), db, defaultMax, roomBroadcaster) // Singular alias

	// Chat backchannel: /rooms/:roomId/messages
	chat.ChatModule(router.Group("/rooms"), db, broadcasters...)
	chat.ChatModule(router.Group("/room"), db, broadcasters...)

	// Users: /users/:userId, /users/portfolio, /users/stats
	user.UserModule(router.Group("/users"), db)
	user.UserModule(router.Group("/user"), db) // Singular alias

	// Topics: /topics/prompts
	topic.TopicModule(router.Group("/topics"), db)
	topic.TopicModule(router.Group("/topic"), db)

	// Stats: /stats/network
	stats.StatsModule(router.Group("/stats"), db, sockServer...)

	// WebRTC: /webrtc/ice-servers
	webrtc.WebRTCModule(router.Group("/webrtc"), cfg)
}
