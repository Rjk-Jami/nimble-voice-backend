package room

import (
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func RoomModule(router *gin.RouterGroup, db *gorm.DB, defaultMaxParticipants ...int) {
	maxP := 6
	if len(defaultMaxParticipants) > 0 && defaultMaxParticipants[0] >= 2 && defaultMaxParticipants[0] <= 20 {
		maxP = defaultMaxParticipants[0]
	}
	service := NewRoomServiceWithConfig(db, maxP)
	controller := NewRoomController(service)
	RoomRouter(router, controller)
}
