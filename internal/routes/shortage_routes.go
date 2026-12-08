package routes

import (
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"market-erp-backend/internal/handlers"
	"market-erp-backend/internal/middleware"
)

func RegisterShortageRoutes(api *gin.RouterGroup, db *gorm.DB) {
	h := handlers.NewShortageHandler(db)
	api.GET("/shortages", h.List)
	api.GET("/shortages/products", h.SearchProducts)
	api.POST("/shortages", middleware.RequireRole("admin", "cashier", "warehouse"), h.Create)
	api.PUT("/shortages/:id", middleware.RequireRole("admin", "cashier", "warehouse"), h.Update)
	api.PATCH("/shortages/:id/status", middleware.RequireRole("admin", "cashier", "warehouse"), h.SetStatus)
	api.DELETE("/shortages/:id", middleware.RequireAdmin(), h.Delete)
}
