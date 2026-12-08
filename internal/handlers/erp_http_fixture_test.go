package handlers

import (
	"github.com/gin-gonic/gin"
	"market-erp-backend/internal/middleware"
	"net/http/httptest"
	"os"
	"testing"
	"time"
)

// Only launched by the sibling backend's opt-in E2E test. It uses the same
// real migrations and handlers, in a unique disposable PostgreSQL schema.
func TestERPHTTPFixtureProcess(t *testing.T) {
	ready := os.Getenv("ERP_E2E_READY_FILE")
	if ready == "" {
		t.Skip("E2E subprocess only")
	}
	t.Setenv("ERP_STORE_ENABLED", "true")
	db := storePostgres(t)
	if err := db.Exec(`INSERT INTO products(id,name,barcode,category,sale_price,is_campaign,campaign_price) VALUES (1,'Central E2E','00001','Test',10,true,8.50);
INSERT INTO stock_movements(product_id,movement_date,type,quantity) VALUES (1,CURRENT_DATE,'in',3)`).Error; err != nil {
		t.Fatal(err)
	}
	gin.SetMode(gin.TestMode)
	r := gin.New()
	catalog := NewStoreCatalogHandler(db)
	orders := NewOnlineOrderHandler(db)
	r.GET("/api/store/products", catalog.List)
	r.GET("/api/store/products/:id", catalog.Get)
	api := r.Group("/api/integration", middleware.ServiceAuth(os.Getenv("ERP_E2E_TOKEN")))
	api.POST("/orders", orders.Create)
	api.GET("/orders/:id", orders.Get)
	api.PUT("/orders/:id/status", orders.Status)
	api.POST("/orders/:id/collect", orders.Collect)
	api.GET("/outbox", orders.Outbox)
	api.POST("/outbox/:id/ack", orders.Ack)
	stop := make(chan struct{}, 1)
	api.POST("/__test_stop", func(c *gin.Context) {
		select {
		case stop <- struct{}{}:
		default:
		}
		c.Status(204)
	})
	api.GET("/__test_stats", func(c *gin.Context) {
		var counts struct {
			Orders    int64 `json:"orders"`
			Sales     int64 `json:"sales"`
			SaleItems int64 `json:"sale_items"`
			Out       int64 `json:"out"`
			Pending   int64 `json:"pending"`
		}
		err := db.Raw(`SELECT (SELECT COUNT(*) FROM online_orders) AS orders,(SELECT COUNT(*) FROM sales) AS sales,(SELECT COUNT(*) FROM sale_items) AS sale_items,(SELECT COUNT(*) FROM stock_movements WHERE type='out') AS out,(SELECT COUNT(*) FROM online_outbox WHERE delivered_at IS NULL) AS pending`).Scan(&counts).Error
		if err != nil {
			c.Status(500)
			return
		}
		c.JSON(200, counts)
	})
	s := httptest.NewServer(r)
	defer s.Close()
	if err := os.WriteFile(ready, []byte(s.URL), 0600); err != nil {
		t.Fatal(err)
	}
	select {
	case <-stop:
	case <-time.After(60 * time.Second):
		t.Fatal("E2E fixture deadline exceeded")
	}
}
