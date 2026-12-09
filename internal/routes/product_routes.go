package routes

import (
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"market-erp-backend/internal/handlers"
	"market-erp-backend/internal/middleware"
)

func RegisterProductRoutes(api *gin.RouterGroup, db *gorm.DB) {
	handler := handlers.NewProductHandler(db)
	api.PUT("/products/:id/online", middleware.RequireAdmin(), handler.UpdateOnline)
	api.POST("/products/online/bulk", middleware.RequireAdmin(), handler.BulkOnline)
	api.POST("/products", handler.Create)
	api.GET("/products", handler.List)
	api.POST("/products/bulk-import", handler.BulkImport)
	api.GET("/products/barcode/:barcode", handler.GetByBarcode)
	api.GET("/products/:id", handler.Get)
	api.PUT("/products/:id", handler.Update)
	api.POST("/products/:id/image-from-url", middleware.RequireRole("admin", "warehouse"), handler.ImportImage)
	api.POST("/products/:id/image-upload", middleware.RequireRole("admin", "warehouse"), handler.UploadImage)
	api.DELETE("/products/:id/image", middleware.RequireRole("admin", "warehouse"), handler.RemoveImage)
	api.PUT("/products/:id/favorite", handler.ToggleFavorite)
	api.DELETE("/products/:id", handler.Delete)
	api.GET("/products/:id/stock", handler.Stock)
}
