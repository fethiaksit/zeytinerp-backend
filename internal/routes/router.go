package routes

import (
	"log"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"market-erp-backend/internal/handlers"
	"market-erp-backend/internal/middleware"
)

func SetupRouter(db *gorm.DB, jwtSecret string, corsAllowedOrigins []string) *gin.Engine {
	router := gin.New()
	_ = router.SetTrustedProxies([]string{"127.0.0.1", "::1"})
	router.Use(gin.Logger(), gin.Recovery(), middleware.CORS(corsAllowedOrigins))
	router.NoRoute(handlers.EndpointNotFound)
	router.NoMethod(handlers.EndpointNotFound)

	authHandler := handlers.NewAuthHandler(db, jwtSecret)

	public := router.Group("/")
	public.GET("/health", handlers.Health)
	public.GET("/uploads/invoices/*filepath", handlers.ServeInvoiceFile)
	public.GET("/api/product-images/:filename", handlers.ServeProductImage)
	if os.Getenv("ERP_STORE_ENABLED") == "true" {
		RegisterStoreRoutes(router, db)
		RegisterIntegrationRoutes(router, db, os.Getenv("ERP_SERVICE_TOKEN"))
	}
	RegisterExchangeRateRoutes(public, db)

	// Public Read-Only Mobile API Routes for Zeytin Mobil
	mobileHandler := handlers.NewMobileHandler(db)
	mobile := router.Group("/api/mobile")
	mobile.Use(middleware.RateLimit(300, time.Minute))
	{
		mobile.GET("/products", mobileHandler.ListProducts)
		mobile.GET("/products/:id", mobileHandler.GetProduct)
		mobile.GET("/products/new-arrivals", mobileHandler.ListProducts)
		mobile.GET("/products/price-drops", mobileHandler.ListProducts)
		mobile.GET("/categories", mobileHandler.Categories)
	}
	// A phone number is a lookup key, never proof of financial-data ownership.
	// Customer self-service requires a separately verified identity binding;
	// until then only authorized ERP staff may use these endpoints.
	finance := router.Group("/api/mobile/customer", middleware.AuthRequired(jwtSecret), middleware.RequireRole("admin", "cashier"))
	finance.GET("/profile", mobileHandler.GetCustomerProfile)
	finance.GET("/transactions", mobileHandler.GetCustomerTransactions)

	auth := router.Group("/api/auth")
	auth.POST("/login", middleware.RateLimit(10, time.Minute), authHandler.Login)

	api := router.Group("/api")
	api.Use(middleware.AuthRequired(jwtSecret))

	api.GET("/auth/me", authHandler.Me)
	RegisterAdminEmployeeRoutes(api, db)
	RegisterDashboardRoutes(api, db)
	RegisterDebtSnapshotRoutes(api, db)
	RegisterMoneyAnalysisRoutes(api, db)
	RegisterFinanceCenterRoutes(api, db)
	RegisterCashReportRoutes(api, db)
	RegisterSupplierRoutes(api, db)
	RegisterSupplierTransactionRoutes(api, db)
	RegisterExpenseRoutes(api, db)
	RegisterIncomeEntryRoutes(api, db)
	RegisterEmployeeRoutes(api, db)
	RegisterEmployeeTransactionRoutes(api, db)
	RegisterFinancialDebtRoutes(api, db)
	RegisterBankWalletRoutes(api, db)
	RegisterWalletRoutes(api, db)
	RegisterProductRoutes(api, db)
	RegisterCategoryRoutes(api, db)
	RegisterStockMovementRoutes(api, db)
	RegisterBreadDeliveryRoutes(api, db)
	RegisterSaleRoutes(api, db)
	RegisterCustomerRoutes(api, db)
	RegisterCustomerTransactionRoutes(api, db)

	return router
}

func LogRoutes(router *gin.Engine) {
	registeredRoutes := router.Routes()
	sort.Slice(registeredRoutes, func(i, j int) bool {
		if registeredRoutes[i].Path == registeredRoutes[j].Path {
			return registeredRoutes[i].Method < registeredRoutes[j].Method
		}
		return registeredRoutes[i].Path < registeredRoutes[j].Path
	})
	for _, route := range registeredRoutes {
		visibility := "PROTECTED"
		if route.Path == "/health" || route.Path == "/api/auth/login" || route.Path == "/api/exchange-rates/latest" || route.Path == "/uploads/invoices/*filepath" || route.Path == "/api/product-images/:filename" || (strings.HasPrefix(route.Path, "/api/mobile") && !strings.HasPrefix(route.Path, "/api/mobile/customer")) {
			visibility = "PUBLIC"
		}
		log.Printf("ROUTE %-9s %-7s %s", visibility, route.Method, route.Path)
	}
}
