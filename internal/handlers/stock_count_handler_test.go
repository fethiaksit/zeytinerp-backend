package handlers

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"market-erp-backend/internal/models"
	"market-erp-backend/internal/services"
)

func setupStockCountTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&models.Product{}, &models.StockMovement{}); err != nil {
		t.Fatal(err)
	}
	return db
}

func TestStockCountTwoWayCorrectionAndSummary(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := setupStockCountTestDB(t)
	b1 := "8690001"
	b2 := "8690002"
	p1 := models.Product{Name: "Süt 1L", Barcode: &b1, SalePrice: decimal.RequireFromString("30.00"), IsActive: true}
	p2 := models.Product{Name: "Ekmek", Barcode: &b2, SalePrice: decimal.RequireFromString("12.50"), IsActive: true}
	if err := db.Create(&p1).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&p2).Error; err != nil {
		t.Fatal(err)
	}
	// Initial stock for p1 = 10
	if err := db.Create(&models.StockMovement{ProductID: p1.ID, Type: "in", Quantity: decimal.NewFromInt(10), Note: "init"}).Error; err != nil {
		t.Fatal(err)
	}

	h := NewStockCountHandler(db)
	r := gin.New()
	r.POST("/api/stock-counts/preview", h.Preview)
	r.POST("/api/stock-counts/commit", h.Commit)
	r.GET("/api/stock-counts/summary", h.Summary)

	// Commit negative correction on p1 (10 -> 7, diff = -3) and positive correction on p2 (0 -> 5, diff = +5)
	body, _ := json.Marshal(map[string]any{
		"entries": []map[string]any{
			{"product_id": p1.ID, "counted_qty": 7, "note": "Raf sayımı"},
			{"barcode": "8690002", "counted_qty": 5, "note": "İlk sayım"},
		},
	})
	req := httptest.NewRequest(http.MethodPost, "/api/stock-counts/commit", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", w.Code, w.Body.String())
	}

	s1, err := services.ProductStock(db, p1.ID)
	if err != nil || !s1.Equal(decimal.NewFromInt(7)) {
		t.Fatalf("expected p1 stock 7, got %s (err=%v)", s1.String(), err)
	}
	s2, err := services.ProductStock(db, p2.ID)
	if err != nil || !s2.Equal(decimal.NewFromInt(5)) {
		t.Fatalf("expected p2 stock 5, got %s (err=%v)", s2.String(), err)
	}

	// Summary check
	req = httptest.NewRequest(http.MethodGet, "/api/stock-counts/summary", nil)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 on summary, got %d", w.Code)
	}
}
