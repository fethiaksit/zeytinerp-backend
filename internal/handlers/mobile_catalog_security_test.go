package handlers

import (
	"github.com/gin-gonic/gin"
	"net/http/httptest"
	"testing"
)

func TestMobileCatalogHidesInactiveAndPreservesLeadingZeroBarcode(t *testing.T) {
	db := storePostgres(t)
	if err := db.Exec(`INSERT INTO products(id,name,barcode,sale_price,is_active) VALUES (1,'Inactive','inactive',10,false),(2,'Active','001',10,true)`).Error; err != nil {
		t.Fatal(err)
	}
	r := gin.New()
	h := NewMobileHandler(db)
	r.GET("/products/:id", h.GetProduct)
	request := func(path string, want int) string {
		t.Helper()
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if w.Code != want {
			t.Fatalf("%s: %d want %d %s", path, w.Code, want, w.Body.String())
		}
		return w.Body.String()
	}
	request("/products/1", 404)
	request("/products/001", 200)
	request("/products/unknown", 404)
	// This schema belongs only to this test; a failed stock query must never
	// become a successful product response with an invented zero balance.
	if err := db.Exec("DROP TABLE stock_movements CASCADE").Error; err != nil {
		t.Fatal(err)
	}
	request("/products/2", 503)
}
