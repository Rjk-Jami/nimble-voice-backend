package auth

import (
	"nimble-voice-backend/config"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func AuthModule(router *gin.RouterGroup, db *gorm.DB, cfgs ...*config.Config) {
	var cfg *config.Config
	if len(cfgs) > 0 {
		cfg = cfgs[0]
	}
	service := NewAuthServiceWithConfig(db, cfg)
	controller := NewAuthController(service, cfg)
	AuthRouter(router, controller)
}
