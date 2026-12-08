package routes

import (
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"market-erp-backend/internal/handlers"
	"market-erp-backend/internal/middleware"
)

func RegisterIntegrationRoutes(router *gin.Engine, db *gorm.DB, token string) {
	h := handlers.NewOnlineOrderHandler(db)
	api := router.Group("/api/integration")
	api.Use(middleware.ServiceAuth(token))
	api.POST("/orders", h.Create)
	api.GET("/orders/:id", h.Get)
	api.PUT("/orders/:id/status", h.Status)
	api.POST("/orders/:id/collect", h.Collect)
	api.GET("/outbox", h.Outbox)
	api.POST("/outbox/:id/ack", h.Ack)
}
