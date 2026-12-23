package room

import (
	"nimble-voice-backend/internal/contracts"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func RoomModule(router *gin.RouterGroup, db *gorm.DB, defaultMaxParticipants ...int) {
	maxP := 6
	if len(defaultMaxParticipants) > 0 && defaultMaxParticipants[0] >= 2 && defaultMaxParticipants[0] <= 20 {
		maxP = defaultMaxParticipants[0]
	}
	RoomModuleWithBroadcaster(router, db, maxP, nil)
}

func RoomModuleWithBroadcaster(router *gin.RouterGroup, db *gorm.DB, defaultMaxParticipants int, broadcaster contracts.RoomBroadcaster) {
	maxP := 6
	if defaultMaxParticipants >= 2 && defaultMaxParticipants <= 20 {
		maxP = defaultMaxParticipants
	}
	service := NewRoomServiceWithConfig(db, maxP)
	if broadcaster != nil {
		if rs, ok := service.(*RoomService); ok {
			rs.SetBroadcaster(broadcaster)
		}
	}
	controller := NewRoomController(service)
	RoomRouter(router, controller)
}
