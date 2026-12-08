package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	erpdb "market-erp-backend/internal/db"
	"market-erp-backend/internal/models"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func storePostgres(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := os.Getenv("ERP_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("ERP_TEST_POSTGRES_DSN must point to disposable PostgreSQL")
	}
	u, err := url.Parse(dsn)
	if err != nil || u.Scheme != "postgres" || u.Hostname() != "127.0.0.1" || u.Port() != "55439" || u.Path != "/central_erp_test" {
		t.Fatal("refusing PostgreSQL tests outside dedicated local central_erp_test on 127.0.0.1:55439")
	}
	root, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	schema := fmt.Sprintf("erp_store_test_%d", time.Now().UnixNano())
	if err = root.Exec("CREATE SCHEMA " + schema).Error; err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	q.Set("search_path", schema)
	u.RawQuery = q.Encode()
	db, err := gorm.Open(postgres.Open(u.String()), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		pool, _ := db.DB()
		_ = pool.Close()
		_ = root.Exec("DROP SCHEMA " + schema + " CASCADE").Error
		pool, _ = root.DB()
		_ = pool.Close()
	})
	// Existing ERP deployments predate migrations 019-021 and already have these
	// customer tables. Bootstrap their current model shape only in this test schema.
	if err := db.AutoMigrate(&models.Customer{}, &models.CustomerTransaction{}); err != nil {
		t.Fatal(err)
	}
	if err := erpdb.RunMigrations(context.Background(), db, filepath.Join("..", "..", "migrations")); err != nil {
		t.Fatal(err)
	}

	return db
}

func storeRouter(db *gorm.DB) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	h := NewStoreCatalogHandler(db)
	r.GET("/api/store/products", h.List)
	r.GET("/api/store/products/barcode/:barcode", h.ByBarcode)
	r.GET("/api/store/products/:id/stock", h.Stock)
	r.GET("/api/store/products/:id", h.Get)
	r.GET("/api/store/categories", h.Categories)
	r.GET("/api/store/campaigns", h.Campaigns)
	return r
}

func TestStorePriceFilterRequiresBoundedFixedPoint(t *testing.T) {
	db, err := gorm.Open(postgres.Open("host=127.0.0.1 port=1 user=test dbname=test sslmode=disable"), &gorm.Config{DisableAutomaticPing: true, DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{"1e2147483647", "1e-2147483647", "1E2", "-1", "+1", "1.001", "10000000000", strings.Repeat("9", 1000)} {
		for _, key := range []string{"minPrice", "maxPrice", "min_price", "max_price"} {
			t.Run(key+"/"+raw[:min(len(raw), 30)], func(t *testing.T) {
				res := httptest.NewRecorder()
				// Invalid inputs must fail before touching a database.
				storeRouter(db).ServeHTTP(res, httptest.NewRequest("GET", "/api/store/products?"+key+"="+url.QueryEscape(raw), nil))
				if res.Code != 400 {
					t.Fatalf("status=%d, want 400", res.Code)
				}
			})
		}
	}
}

func TestStoreCatalogVisibilityCampaignsAndPrivacy(t *testing.T) {
	db := storePostgres(t)
	seed := `INSERT INTO products(id,name,barcode,category,brand,sale_price,purchase_price,is_active,is_online_active,is_campaign,campaign_price,campaign_start_at,campaign_end_at) VALUES
 (1,'Online','00123','Gıda','Marka',10.20,1,true,true,true,9.10,NOW()-INTERVAL '1 hour',NOW()+INTERVAL '1 hour'),
 (2,'Offline','002','Gıda','Marka',10,1,true,false,false,NULL,NULL,NULL),
 (3,'Inactive','003','Gıda','Marka',10,1,false,true,false,NULL,NULL,NULL),
 (4,'Zero','004','Gıda','Marka',0,0,true,true,false,NULL,NULL,NULL),
 (5,'Expired','005','İçecek','Diğer',20,1,true,true,true,15,NULL,NOW()-INTERVAL '1 second'),
 (6,'Future','006','İçecek','Diğer',30,1,true,true,true,25,NOW()+INTERVAL '1 hour',NULL),
 (7,'InvalidNaN','007','Gıda','Marka','NaN',1,true,true,false,NULL,NULL,NULL)`
	if err := db.Exec(seed).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("INSERT INTO stock_movements(product_id,movement_date,type,quantity,unit_price) VALUES (1,CURRENT_DATE,'in',5,1),(1,CURRENT_DATE,'out',2,1)").Error; err != nil {
		t.Fatal(err)
	}
	r := storeRouter(db)
	request := func(path string) *httptest.ResponseRecorder {
		res := httptest.NewRecorder()
		r.ServeHTTP(res, httptest.NewRequest("GET", path, nil))
		return res
	}
	res := request("/api/store/products?limit=2&sort=price_asc")
	if res.Code != 200 {
		t.Fatalf("HTTP %d: %s", res.Code, res.Body.String())
	}
	var body struct {
		Data []struct {
			ID         string
			Price      string
			Stock      string
			IsCampaign bool `json:"is_campaign"`
		}
		Pagination struct{ Total int }
	}
	if err := json.Unmarshal(res.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Pagination.Total != 3 || len(body.Data) != 2 || body.Data[0].ID != "1" || body.Data[0].Price != "9.10" || body.Data[0].Stock != "3" || !body.Data[0].IsCampaign {
		t.Fatalf("unexpected catalog: %s", res.Body.String())
	}
	for _, field := range []string{"purchase_price", "profit", "supplier", "critical_stock"} {
		if strings.Contains(res.Body.String(), field) {
			t.Errorf("private field leaked: %s", field)
		}
	}
	for _, id := range []int{2, 3, 4} {
		if got := request(fmt.Sprintf("/api/store/products/%d", id)); got.Code != 404 {
			t.Errorf("unpublished product %d: %d", id, got.Code)
		}
	}
	barcode := request("/api/store/products/barcode/00123")
	if barcode.Code != 200 || !strings.Contains(barcode.Body.String(), `"barcode":"00123"`) {
		t.Errorf("barcode lost leading zeros: %s", barcode.Body.String())
	}
	campaigns := request("/api/store/campaigns")
	if campaigns.Code != 200 || strings.Contains(campaigns.Body.String(), "Expired") || strings.Contains(campaigns.Body.String(), "Future") {
		t.Errorf("invalid campaign dates: %s", campaigns.Body.String())
	}
	var salePrice string
	if err := db.Raw("SELECT sale_price::text FROM products WHERE id=1").Scan(&salePrice).Error; err != nil || salePrice != "10.20" {
		t.Errorf("physical price changed: %s %v", salePrice, err)
	}
	res = request("/api/store/products?search=00123&brand=Marka&category=G%C4%B1da&minPrice=9&maxPrice=10&inStock=true&isCampaign=true")
	if res.Code != 200 || !strings.Contains(res.Body.String(), `"total":1`) {
		t.Errorf("filters failed: %s", res.Body.String())
	}
	res = request("/api/store/products?ids=5,6")
	if res.Code != 200 || !strings.Contains(res.Body.String(), `"total":2`) || strings.Contains(res.Body.String(), `"barcode":"00123"`) {
		t.Errorf("batch ID filter failed: %s", res.Body.String())
	}
	for _, query := range []string{"limit=1000000", "page=-1", "sort=price;DROP%20TABLE%20products", "minPrice=NaN", "inStock=maybe", "ids=1,bad"} {
		if got := request("/api/store/products?" + query); got.Code != 400 {
			t.Errorf("invalid query accepted %s: %d", query, got.Code)
		}
	}
	if got := request("/api/store/products/1/stock"); got.Code != 200 || !strings.Contains(got.Body.String(), `"stock":"3"`) {
		t.Errorf("stock: %s", got.Body.String())
	}
}

func TestOnlineCatalogMigrationPreservesLegacyProducts(t *testing.T) {
	db := storePostgres(t)
	if err := db.Exec("INSERT INTO products(id,name,sale_price,purchase_price) VALUES(10,'Legacy',2,1)").Error; err != nil {
		t.Fatal(err)
	}
	var online bool
	if err := db.Raw("SELECT is_online_active FROM products WHERE id=10").Scan(&online).Error; err != nil || !online {
		t.Fatalf("default visibility not preserved: %v %v", online, err)
	}
	if err := db.Exec("UPDATE products SET campaign_start_at=NOW(), campaign_end_at=NOW()-INTERVAL '1 day' WHERE id=10").Error; err == nil {
		t.Error("inverted campaign interval accepted")
	}
}
