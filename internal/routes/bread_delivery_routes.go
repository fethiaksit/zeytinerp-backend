package routes

import (
    "github.com/gin-gonic/gin"
    "gorm.io/gorm"

    "market-erp-backend/internal/handlers"
    "market-erp-backend/internal/middleware"
)

func RegisterBreadDeliveryRoutes(api *gin.RouterGroup, db *gorm.DB) {
    handler := handlers.NewBreadDeliveryHandler(db)
    api.GET("/bread-deliveries/products", handler.Products)
    api.GET("/bread-deliveries", handler.List)
    api.PUT("/bread-deliveries/products/:id/price", middleware.RequireRole("admin", "cashier", "warehouse"), handler.UpdatePurchasePrice)
    api.POST("/bread-deliveries", middleware.RequireRole("admin", "cashier", "warehouse"), handler.Create)
    api.PUT("/bread-deliveries/:id", middleware.RequireRole("admin", "cashier", "warehouse"), handler.Update)
    api.DELETE("/bread-deliveries/:id", middleware.RequireRole("admin", "cashier", "warehouse"), handler.Delete)
}
