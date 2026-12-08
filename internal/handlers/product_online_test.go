package handlers

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"market-erp-backend/internal/middleware"
)

func TestOnlineProductManagementPreservesPhysicalPriceAndBulkIsAtomic(t *testing.T) {
	db := storePostgres(t)
	if err := db.Exec(`INSERT INTO products(id,name,barcode,category,sale_price) VALUES (1,'First','001','Food',10),(2,'Second','002','Food',20),(3,'Other','003','Other',30)`).Error; err != nil {
		t.Fatal(err)
	}
	r := gin.New()
	r.Use(func(c *gin.Context) { c.Set("role", c.GetHeader("X-Test-Role")) })
	h := NewProductHandler(db)
	r.PUT("/products/:id/online", middleware.RequireAdmin(), h.UpdateOnline)
	r.PUT("/products/:id", middleware.RequireAdmin(), h.Update)
	r.POST("/products/online/bulk", middleware.RequireAdmin(), h.BulkOnline)
	request := func(method, path, body, role string, want int) {
		t.Helper()
		w := httptest.NewRecorder()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Test-Role", role)
		r.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("%s: %d want %d: %s", path, w.Code, want, w.Body.String())
		}
	}
	valid := `{"is_online_active":true,"is_campaign":true,"campaign_price":"8.50","online_description":"Online description","online_sort_order":2}`
	request("PUT", "/products/1/online", valid, "cashier", 403)
	request("PUT", "/products/1/online", valid, "admin", 200)
	var price, campaign string
	db.Raw("SELECT sale_price::text,campaign_price::text FROM products WHERE id=1").Row().Scan(&price, &campaign)
	if price != "10.00" || campaign != "8.50" {
		t.Fatalf("physical/campaign price = %s/%s", price, campaign)
	}
	request("PUT", "/products/1", `{"name":"First edited","barcode":"001","category":"Food","purchase_price":"1","sale_price":"10","critical_stock":"0"}`, "admin", 200)
	var settings struct {
		IsCampaign        bool
		OnlineDescription string
		CampaignPrice     string
	}
	db.Raw("SELECT is_campaign,online_description,campaign_price::text FROM products WHERE id=1").Scan(&settings)
	if !settings.IsCampaign || settings.OnlineDescription != "Online description" || settings.CampaignPrice != "8.50" {
		t.Fatalf("legacy edit erased online settings: %+v", settings)
	}
	request("PUT", "/products/1/online", strings.Replace(valid, "8.50", "11.00", 1), "admin", 400)
	request("PUT", "/products/1/online", strings.Replace(valid, "8.50", "1e2147483647", 1), "admin", 400)
	request("PUT", "/products/1/online", strings.Replace(valid, `"online_sort_order":2`, `"online_sort_order":2,"campaign_start_at":"2027-02-02T00:00:00Z","campaign_end_at":"2027-02-01T00:00:00Z"`, 1), "admin", 400)
	request("POST", "/products/online/bulk", `{"category":"Food","action":"price_percent","percent":"-10","dry_run":true}`, "admin", 200)
	db.Raw("SELECT sale_price::text FROM products WHERE id=2").Scan(&price)
	if price != "20.00" {
		t.Fatalf("preview changed price: %s", price)
	}
	request("POST", "/products/online/bulk", `{"category":"Food","action":"price_percent","percent":"-10"}`, "admin", 200)
	db.Raw("SELECT sale_price::text FROM products WHERE id=2").Scan(&price)
	if price != "18.00" {
		t.Fatalf("bulk price: %s", price)
	}
	if err := db.Exec("UPDATE products SET is_campaign=false WHERE id=1; UPDATE products SET is_campaign=true,campaign_price=17.50 WHERE id=2").Error; err != nil {
		t.Fatal(err)
	}
	request("POST", "/products/online/bulk", `{"category":"Food","action":"price_percent","percent":"-10"}`, "admin", 400)
	db.Raw("SELECT sale_price::text FROM products WHERE id=1").Scan(&price)
	if price != "9.00" {
		t.Fatalf("later invalid product left a partial bulk price: %s", price)
	}
	request("POST", "/products/online/bulk", `{"ids":[1,999],"action":"unpublish"}`, "admin", 404)
	var online bool
	db.Raw("SELECT is_online_active FROM products WHERE id=1").Scan(&online)
	if !online {
		t.Fatal("missing target caused partial update")
	}
	request("POST", "/products/online/bulk", `{"action":"unpublish"}`, "admin", 400)
	request("POST", "/products/online/bulk", `{"ids":[1],"action":"unpublish"}`, "admin", 200)
	db.Raw("SELECT is_online_active FROM products WHERE id=1").Scan(&online)
	if online {
		t.Fatal("selected product remains online")
	}
}
