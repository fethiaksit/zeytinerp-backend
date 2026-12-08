package routes

import (
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"market-erp-backend/internal/handlers"
	"market-erp-backend/internal/middleware"
	"time"
)

func RegisterStoreRoutes(router *gin.Engine, db *gorm.DB) {
	h := handlers.NewStoreCatalogHandler(db)
	store := router.Group("/api/store")
	store.Use(middleware.RateLimit(600, time.Minute))
	store.GET("/products", h.List)
	store.GET("/products/barcode/:barcode", h.ByBarcode)
	store.GET("/products/:id/stock", h.Stock)
	store.GET("/products/:id", h.Get)
	store.GET("/categories", h.Categories)
	store.GET("/campaigns", h.Campaigns)
}
