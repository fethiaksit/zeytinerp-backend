package handlers

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/gin-gonic/gin"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"market-erp-backend/internal/models"
)

func testShortageServer(t *testing.T) (*gin.Engine, *gorm.DB) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	dsn := fmt.Sprintf("file:%s?mode=memory&cache=shared", url.QueryEscape(t.Name()))
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&models.Product{}, &models.ShortageItem{}); err != nil {
		t.Fatal(err)
	}
	h := NewShortageHandler(db)
	r := gin.New()
	r.GET("/shortages", h.List)
	r.GET("/products", h.SearchProducts)
	r.POST("/shortages", h.Create)
	r.PUT("/shortages/:id", h.Update)
	r.PATCH("/shortages/:id/status", h.SetStatus)
	r.DELETE("/shortages/:id", h.Delete)
	return r, db
}

func shortageRequest(t *testing.T, r *gin.Engine, method, path, body string, want int) map[string]json.RawMessage {
	t.Helper()
	req := httptest.NewRequest(method, path, bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != want {
		t.Fatalf("%s %s: status %d, want %d; body: %s", method, path, w.Code, want, w.Body.String())
	}
	var result map[string]json.RawMessage
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatalf("decode %s: %v", w.Body.String(), err)
	}
	return result
}

func TestShortageManualLifecycle(t *testing.T) {
	r, db := testShortageServer(t)
	resp := shortageRequest(t, r, http.MethodPost, "/shortages", `{"product_name":" Koli Yumurta ","quantity":3,"note":"Raf boş"}`, 201)
	var item models.ShortageItem
	if err := json.Unmarshal(resp["data"], &item); err != nil { t.Fatal(err) }
	if item.ProductName != "Koli Yumurta" || item.Status != "pending" || item.Quantity != 3 { t.Fatalf("created: %+v", item) }
	shortageRequest(t, r, http.MethodPatch, fmt.Sprintf("/shortages/%d/status", item.ID), `{"status":"ordered"}`, 200)
	shortageRequest(t, r, http.MethodPatch, fmt.Sprintf("/shortages/%d/status", item.ID), `{"status":"received","received_quantity":1}`, 200)
	shortageRequest(t, r, http.MethodPatch, fmt.Sprintf("/shortages/%d/status", item.ID), `{"status":"received","received_quantity":3}`, 400)
	var partial models.ShortageItem
	if err := db.First(&partial, item.ID).Error; err != nil { t.Fatal(err) }
	if partial.ReceivedQuantity != 1 || partial.Status != "ordered" { t.Fatalf("partial: %+v", partial) }
	shortageRequest(t, r, http.MethodPatch, fmt.Sprintf("/shortages/%d/status", item.ID), `{"status":"received","received_quantity":2}`, 200)
	var got models.ShortageItem
	if err := db.First(&got, item.ID).Error; err != nil { t.Fatal(err) }
	if got.Status != "received" || got.ReceivedAt == nil || got.ReceivedQuantity != 3 { t.Fatalf("status: %+v", got) }
	shortageRequest(t, r, http.MethodPut, fmt.Sprintf("/shortages/%d", item.ID), `{"product_name":"Yumurta","quantity":5}`, 409)
	open := shortageRequest(t, r, http.MethodGet, "/shortages", "", 200)
	var active []models.ShortageItem
	if err := json.Unmarshal(open["data"], &active); err != nil { t.Fatal(err) }
	if len(active) != 0 { t.Fatalf("expected no active items, got %d", len(active)) }
	shortageRequest(t, r, http.MethodPatch, fmt.Sprintf("/shortages/%d/status", item.ID), `{"status":"pending"}`, 200)
	got = models.ShortageItem{} // Read into a fresh model so prior pointer values cannot persist.
	if err := db.First(&got, item.ID).Error; err != nil { t.Fatal(err) }
	if got.ReceivedAt != nil || got.ReceivedQuantity != 0 { t.Fatal("reopened item retained received_at") }
}

func TestShortageCatalogAndValidation(t *testing.T) {
	r, db := testShortageServer(t)
	product := models.Product{Name: "Coca-Cola 1 L", IsActive: true}
	if err := db.Create(&product).Error; err != nil { t.Fatal(err) }
	p := shortageRequest(t, r, http.MethodGet, "/products?q=coca", "", 200)
	var choices []map[string]interface{}
	if err := json.Unmarshal(p["data"], &choices); err != nil { t.Fatal(err) }
	if len(choices) != 1 { t.Fatalf("expected 1 product, got %d", len(choices)) }
	created := shortageRequest(t, r, http.MethodPost, "/shortages", fmt.Sprintf(`{"product_id":%d,"product_name":"Yanlış isim","quantity":2}`, product.ID), 201)
	var item models.ShortageItem
	if err := json.Unmarshal(created["data"], &item); err != nil { t.Fatal(err) }
	if item.ProductName != product.Name || item.ProductID == nil || *item.ProductID != product.ID { t.Fatalf("product: %+v", item) }
	shortageRequest(t, r, http.MethodPost, "/shortages", `{"product_name":"X","quantity":0}`, 400)
	shortageRequest(t, r, http.MethodPost, "/shortages", `{"product_name":"X","quantity":1,"note":"ok"}`, 201)
	shortageRequest(t, r, http.MethodPatch, fmt.Sprintf("/shortages/%d/status", item.ID), `{"status":"invalid"}`, 400)
}
