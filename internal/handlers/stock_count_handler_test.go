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

func doCountRequest(r *gin.Engine, method, path string, payload any) *httptest.ResponseRecorder {
	var body []byte
	if payload != nil {
		body, _ = json.Marshal(payload)
	}
	req := httptest.NewRequest(method, path, bytes.NewReader(body))
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestStockCountAllScenarios(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := setupStockCountTestDB(t)
	b1, b2, b3 := "8690001", "8690002", "8690003"
	p1 := models.Product{Name: "Süt 1L", Barcode: &b1, SalePrice: decimal.RequireFromString("30.00"), IsActive: true}
	p2 := models.Product{Name: "Ekmek", Barcode: &b2, SalePrice: decimal.RequireFromString("12.50"), IsActive: true}
	p3 := models.Product{Name: "Peynir", Barcode: &b3, SalePrice: decimal.RequireFromString("95.00"), IsActive: true}
	for _, p := range []*models.Product{&p1, &p2, &p3} {
		if err := db.Create(p).Error; err != nil {
			t.Fatal(err)
		}
	}
	// p1 = 100, p3 = 25, p2 = no movements
	if err := db.Create(&models.StockMovement{ProductID: p1.ID, Type: "in", Quantity: decimal.NewFromInt(100), Note: "init"}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&models.StockMovement{ProductID: p3.ID, Type: "in", Quantity: decimal.NewFromInt(25), Note: "init"}).Error; err != nil {
		t.Fatal(err)
	}

	h := NewStockCountHandler(db)
	r := gin.New()
	r.POST("/api/stock-counts/preview", h.Preview)
	r.POST("/api/stock-counts/commit", h.Commit)
	r.GET("/api/stock-counts/summary", h.Summary)

	// 1. 100 -> 120 (+20)
	w := doCountRequest(r, http.MethodPost, "/api/stock-counts/commit", map[string]any{
		"entries": []map[string]any{{"product_id": p1.ID, "counted_qty": 120, "expected_current_stock": 100, "note": "Sayım 1"}},
	})
	if w.Code != http.StatusCreated {
		t.Fatalf("100->120 failed: %d %s", w.Code, w.Body.String())
	}
	if s, _ := services.ProductStock(db, p1.ID); !s.Equal(decimal.NewFromInt(120)) {
		t.Fatalf("expected 120, got %s", s)
	}

	// 2. 120 -> 80 (-40, negative correction)
	w = doCountRequest(r, http.MethodPost, "/api/stock-counts/commit", map[string]any{
		"entries": []map[string]any{{"product_id": p1.ID, "counted_qty": 80, "expected_current_stock": 120, "note": "Sayım 2"}},
	})
	if w.Code != http.StatusCreated {
		t.Fatalf("120->80 failed: %d %s", w.Code, w.Body.String())
	}
	if s, _ := services.ProductStock(db, p1.ID); !s.Equal(decimal.NewFromInt(80)) {
		t.Fatalf("expected 80, got %s", s)
	}

	// 3. No movements -> initial count (0 -> 15) and 4. Drop p3 to 0 (25 -> 0)
	w = doCountRequest(r, http.MethodPost, "/api/stock-counts/commit", map[string]any{
		"entries": []map[string]any{
			{"barcode": b2, "counted_qty": 15, "expected_current_stock": 0, "note": "İlk sayım"},
			{"product_id": p3.ID, "counted_qty": 0, "expected_current_stock": 25, "note": "Sıfırlama"},
		},
	})
	if w.Code != http.StatusCreated {
		t.Fatalf("initial+zero failed: %d %s", w.Code, w.Body.String())
	}
	if s, _ := services.ProductStock(db, p2.ID); !s.Equal(decimal.NewFromInt(15)) {
		t.Fatalf("expected p2=15, got %s", s)
	}
	if s, _ := services.ProductStock(db, p3.ID); !s.Equal(decimal.Zero) {
		t.Fatalf("expected p3=0, got %s", s)
	}

	// 5. Double commit with stale expected_current_stock -> 409 STALE_STOCK_PREVIEW
	w = doCountRequest(r, http.MethodPost, "/api/stock-counts/commit", map[string]any{
		"entries": []map[string]any{{"barcode": b2, "counted_qty": 15, "expected_current_stock": 0}},
	})
	if w.Code != http.StatusConflict {
		t.Fatalf("expected 409 for stale double commit, got %d %s", w.Code, w.Body.String())
	}

	// 5b. Double commit with current expected_current_stock -> 0 new movements
	w = doCountRequest(r, http.MethodPost, "/api/stock-counts/commit", map[string]any{
		"entries": []map[string]any{{"barcode": b2, "counted_qty": 15, "expected_current_stock": 15}},
	})
	if w.Code != http.StatusCreated {
		t.Fatalf("expected 201 with 0 applied, got %d", w.Code)
	}

	// 6. Concurrent POS sale between preview (80) and commit -> 409 Conflict & rollback
	if err := db.Create(&models.StockMovement{ProductID: p1.ID, Type: "out", Quantity: decimal.NewFromInt(2), Note: "POS satış: 1"}).Error; err != nil {
		t.Fatal(err)
	}
	w = doCountRequest(r, http.MethodPost, "/api/stock-counts/commit", map[string]any{
		"entries": []map[string]any{
			{"product_id": p2.ID, "counted_qty": 20, "expected_current_stock": 15},
			{"product_id": p1.ID, "counted_qty": 80, "expected_current_stock": 80},
		},
	})
	if w.Code != http.StatusConflict {
		t.Fatalf("expected 409 on concurrent POS sale, got %d", w.Code)
	}
	// 8. Verify p2 was rolled back (still 15, not 20!)
	if s, _ := services.ProductStock(db, p2.ID); !s.Equal(decimal.NewFromInt(15)) {
		t.Fatalf("expected rollback of p2 to 15, got %s", s)
	}

	// Summary endpoint
	w = doCountRequest(r, http.MethodGet, "/api/stock-counts/summary", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 summary, got %d", w.Code)
	}
}
