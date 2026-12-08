package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"market-erp-backend/internal/middleware"
	"market-erp-backend/internal/services"
)

func seedOnlineStock(t *testing.T, db *gorm.DB, quantity string) {
	t.Helper()
	if err := db.Exec("INSERT INTO products(id,name,barcode,sale_price,is_active,is_online_active) VALUES(1,'Central','00123',10,true,true)").Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("INSERT INTO stock_movements(product_id,movement_date,type,quantity,unit_price) VALUES(1,CURRENT_DATE,'in',?,1)", quantity).Error; err != nil {
		t.Fatal(err)
	}
}
func onlineRequest(key string) services.OnlineOrderRequest {
	return services.OnlineOrderRequest{Service: "herevemarket", Principal: "guest:" + key, Source: "WEB", IdempotencyKey: key, LegacyOrderID: fmt.Sprintf("%024x", int(key[0])), Customer: services.OnlineCustomer{Title: "Test", Detail: "Test address"}, PaymentMethod: "cash", Items: []services.OnlineItemRequest{{ProductID: 1, Quantity: decimal.NewFromInt(1)}}}
}
func TestOnlineOrderLastUnitConcurrencyAndIdempotency(t *testing.T) {
	db := storePostgres(t)
	seedOnlineStock(t, db, "1")
	service := services.NewOnlineOrderService(db)
	var wg sync.WaitGroup
	start := make(chan struct{})
	results := make(chan error, 2)
	for _, key := range []string{strings.Repeat("a", 32), strings.Repeat("b", 32)} {
		wg.Add(1)
		go func(key string) {
			defer wg.Done()
			<-start
			_, err := service.Create(context.Background(), onlineRequest(key))
			results <- err
		}(key)
	}
	close(start)
	wg.Wait()
	close(results)
	success, insufficient := 0, 0
	for err := range results {
		if err == nil {
			success++
		} else if errors.Is(err, services.ErrOnlineStock) {
			insufficient++
		} else {
			t.Errorf("unexpected error: %v", err)
		}
	}
	if success != 1 || insufficient != 1 {
		t.Fatalf("oversold: success=%d insufficient=%d", success, insufficient)
	}
	var count int64
	db.Table("online_orders").Count(&count)
	if count != 1 {
		t.Fatalf("expected one order, got %d", count)
	}
	db.Table("sales").Count(&count)
	if count != 0 {
		t.Fatal("COD was recorded as collected revenue")
	}
	stock, err := services.AvailableProductStock(db, 1)
	if err != nil || !stock.IsZero() {
		t.Errorf("available stock=%s err=%v", stock, err)
	}
}

func TestOnlineOrderRetryCancelAndCashCollection(t *testing.T) {
	db := storePostgres(t)
	seedOnlineStock(t, db, "3")
	service := services.NewOnlineOrderService(db)
	ctx := context.Background()
	req := onlineRequest(strings.Repeat("a", 32))
	first, err := service.Create(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	req.LegacyOrderID = strings.Repeat("f", 24)
	again, err := service.Create(ctx, req)
	if err != nil || again.ID != first.ID || again.LegacyOrderID != first.LegacyOrderID {
		t.Fatalf("retry duplicated order: %+v %v", again, err)
	}
	changed := req
	changed.Items = []services.OnlineItemRequest{{ProductID: 1, Quantity: decimal.NewFromInt(2)}}
	if _, err = service.Create(ctx, changed); !errors.Is(err, services.ErrOnlineIdempotency) {
		t.Errorf("changed request reused key: %v", err)
	}
	for i := 0; i < 2; i++ {
		if _, err = service.SetStatus(ctx, "herevemarket", first.ID, "cancelled"); err != nil {
			t.Fatal(err)
		}
	}
	stock, err := services.AvailableProductStock(db, 1)
	if err != nil || !stock.Equal(decimal.NewFromInt(3)) {
		t.Fatalf("cancel restored stock more than once: %s %v", stock, err)
	}
	req = onlineRequest(strings.Repeat("b", 32))
	req.Source = "MOBILE"
	order, err := service.Create(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if _, err = service.SetStatus(ctx, "herevemarket", order.ID, "delivered"); err != nil {
			t.Fatal(err)
		}
	}
	var count int64
	db.Table("sales").Count(&count)
	if count != 0 {
		t.Error("delivery alone recorded a collection")
	}
	for i := 0; i < 2; i++ {
		if _, err = service.Collect(ctx, "herevemarket", order.ID); err != nil {
			t.Fatal(err)
		}
	}
	db.Table("sales").Count(&count)
	if count != 1 {
		t.Errorf("duplicate collection: %d", count)
	}
	db.Table("stock_movements").Where("type='out'").Count(&count)
	if count != 1 {
		t.Errorf("duplicate stock consumption: %d", count)
	}
	var source string
	db.Raw("SELECT source FROM sales LIMIT 1").Scan(&source)
	if source != "MOBILE" {
		t.Errorf("lost source %s", source)
	}
}

func TestReservationsProtectAgainstLegacyDirectStockWriters(t *testing.T) {
	db := storePostgres(t)
	seedOnlineStock(t, db, "1")
	service := services.NewOnlineOrderService(db)
	if _, err := service.Create(context.Background(), onlineRequest(strings.Repeat("a", 32))); err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("INSERT INTO stock_movements(product_id,movement_date,type,quantity,unit_price) VALUES(1,CURRENT_DATE,'out',1,10)").Error; err == nil {
		t.Error("legacy POS stole reserved stock")
	}
	if err := db.Exec("DELETE FROM stock_movements WHERE product_id=1 AND type='in'").Error; err == nil {
		t.Error("stock deletion broke reservation")
	}
	if err := db.Exec("UPDATE stock_movements SET quantity=0.5 WHERE product_id=1 AND type='in'").Error; err == nil {
		t.Error("stock update broke reservation")
	}
}

func TestOnlineOrderPriceChangeRollsBackEverything(t *testing.T) {
	db := storePostgres(t)
	seedOnlineStock(t, db, "1")
	service := services.NewOnlineOrderService(db)
	req := onlineRequest(strings.Repeat("a", 32))
	expected := decimal.NewFromInt(9)
	req.ExpectedTotal = &expected
	if _, err := service.Create(context.Background(), req); !errors.Is(err, services.ErrOnlinePriceChanged) {
		t.Fatalf("stale price accepted: %v", err)
	}
	for _, table := range []string{"online_orders", "online_reservations", "online_outbox"} {
		var count int64
		db.Table(table).Count(&count)
		if count != 0 {
			t.Errorf("rollback left %d rows in %s", count, table)
		}
	}
}

func TestPrivateOnlineOrderAPIAndDurableOutbox(t *testing.T) {
	db := storePostgres(t)
	seedOnlineStock(t, db, "1")
	gin.SetMode(gin.TestMode)
	r := storeRouter(db)
	api := r.Group("/api/integration")
	api.Use(middleware.ServiceAuth(strings.Repeat("s", 32)))
	h := NewOnlineOrderHandler(db)
	api.POST("/orders", h.Create)
	api.GET("/outbox", h.Outbox)
	api.POST("/outbox/:id/ack", h.Ack)
	req := onlineRequest(strings.Repeat("a", 32))
	body, _ := json.Marshal(req)
	call := func(method, path string, authorized bool) *httptest.ResponseRecorder {
		request := httptest.NewRequest(method, path, bytes.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Idempotency-Key", req.IdempotencyKey)
		if authorized {
			request.Header.Set("Authorization", "Bearer "+strings.Repeat("s", 32))
		}
		result := httptest.NewRecorder()
		r.ServeHTTP(result, request)
		return result
	}
	if res := call("POST", "/api/integration/orders", false); res.Code != 401 {
		t.Fatalf("public order mutation accepted: %d", res.Code)
	}
	if res := call("POST", "/api/integration/orders", true); res.Code != 201 {
		t.Fatalf("central order failed: %d %s", res.Code, res.Body.String())
	}
	if res := call("GET", "/api/store/products/1", false); res.Code != 200 || !strings.Contains(res.Body.String(), `"stock":"0"`) {
		t.Errorf("catalog did not subtract reservation: %s", res.Body.String())
	}
	if res := call("GET", "/api/integration/outbox", false); res.Code != 401 {
		t.Fatal("private customer outbox was public")
	}
	res := call("GET", "/api/integration/outbox", true)
	var events struct {
		Data []services.OnlineOutboxEvent `json:"data"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &events); err != nil || len(events.Data) != 1 {
		t.Fatalf("missing durable event: %s %v", res.Body.String(), err)
	}
	for i := 0; i < 2; i++ {
		if res := call("POST", fmt.Sprintf("/api/integration/outbox/%d/ack", events.Data[0].ID), true); res.Code != 204 {
			t.Errorf("ack failed: %d", res.Code)
		}
	}
	res = call("GET", "/api/integration/outbox", true)
	if !strings.Contains(res.Body.String(), `"data":[]`) {
		t.Errorf("ack not durable: %s", res.Body.String())
	}
}

func TestOnlineReservationRacesLegacyPOSMovement(t *testing.T) {
	db := storePostgres(t)
	seedOnlineStock(t, db, "1")
	service := services.NewOnlineOrderService(db)
	start := make(chan struct{})
	results := make(chan error, 2)
	go func() {
		<-start
		_, err := service.Create(context.Background(), onlineRequest(strings.Repeat("a", 32)))
		results <- err
	}()
	go func() {
		<-start
		results <- db.Exec("INSERT INTO stock_movements(product_id,movement_date,type,quantity,unit_price) VALUES(1,CURRENT_DATE,'out',1,10)").Error
	}()
	close(start)
	success := 0
	for i := 0; i < 2; i++ {
		err := <-results
		if err == nil {
			success++
			continue
		}
		var state interface{ SQLState() string }
		if !errors.Is(err, services.ErrOnlineStock) && !(errors.As(err, &state) && state.SQLState() == "23514") {
			t.Errorf("unexpected concurrency error %v", err)
		}
	}
	if success != 1 {
		t.Fatalf("POS/online oversell: %d successes", success)
	}
	stock, err := services.AvailableProductStock(db, 1)
	if err != nil || !stock.IsZero() {
		t.Errorf("invalid final availability %s %v", stock, err)
	}
}

func TestPOSCatalogUsesAvailableStockAndKeepsPhysicalPrice(t *testing.T) {
	t.Setenv("ERP_STORE_ENABLED", "true")
	db := storePostgres(t)
	seedOnlineStock(t, db, "3")
	if err := db.Exec("UPDATE products SET is_campaign=true,campaign_price=9 WHERE id=1").Error; err != nil {
		t.Fatal(err)
	}
	service := services.NewOnlineOrderService(db)
	order, err := service.Create(context.Background(), onlineRequest(strings.Repeat("a", 32)))
	if err != nil {
		t.Fatal(err)
	}
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(func(c *gin.Context) { c.Set("user_id", uint(1)); c.Next() })
	products := NewProductHandler(db)
	sales := NewSaleHandler(db)
	r.GET("/products/:id", products.Get)
	r.GET("/products", products.List)
	r.POST("/sales", sales.Create)
	for _, path := range []string{"/products", "/products/1"} {
		res := httptest.NewRecorder()
		r.ServeHTTP(res, httptest.NewRequest("GET", path, nil))
		if res.Code != 200 || !strings.Contains(res.Body.String(), `"stock":"2"`) {
			t.Fatalf("POS catalog ignored reservations: %s", res.Body.String())
		}
	}
	req := httptest.NewRequest("POST", "/sales", strings.NewReader(`{"payment_method":"cash","items":[{"product_id":1,"quantity":"2"}]}`))
	req.Header.Set("Content-Type", "application/json")
	res := httptest.NewRecorder()
	r.ServeHTTP(res, req)
	if res.Code != 201 {
		t.Fatalf("POS sale failed: %d %s", res.Code, res.Body.String())
	}
	var total, source string
	db.Raw("SELECT total_amount::text FROM sales LIMIT 1").Scan(&total)
	db.Raw("SELECT source FROM sales LIMIT 1").Scan(&source)
	if total != "20.00" || source != "POS" {
		t.Errorf("online discount changed physical sale: total=%s source=%s", total, source)
	}
	available, err := services.AvailableProductStock(db, 1)
	if err != nil || !available.IsZero() {
		t.Errorf("shared availability: %s %v", available, err)
	}
	if _, err = service.SetStatus(context.Background(), "herevemarket", order.ID, "cancelled"); err != nil {
		t.Fatal(err)
	}
	available, err = services.AvailableProductStock(db, 1)
	if err != nil || !available.Equal(decimal.NewFromInt(1)) {
		t.Errorf("cancel affected POS stock: %s %v", available, err)
	}
}

func TestStockGuardSeesReservationCommittedWhileWaitingForProductLock(t *testing.T) {
	db := storePostgres(t)
	seedOnlineStock(t, db, "1")
	a := db.Begin()
	b := db.Begin()
	defer func() { a.Rollback(); b.Rollback() }()
	if err := a.Exec("SELECT id FROM products WHERE id=1 FOR UPDATE").Error; err != nil {
		t.Fatal(err)
	}
	var orderID string
	if err := a.Raw(`INSERT INTO online_orders(legacy_order_id,service_scope,principal,source,idempotency_key,request_hash,customer,payment_method) VALUES(?, 'herevemarket','test','WEB',? ,?,CAST(? AS jsonb),'cash') RETURNING id::text`, strings.Repeat("a", 24), strings.Repeat("a", 32), strings.Repeat("f", 64), `{"title":"Test","detail":"Test"}`).Scan(&orderID).Error; err != nil {
		t.Fatal(err)
	}
	if err := a.Exec("INSERT INTO online_reservations(order_id,product_id,quantity) VALUES(CAST(? AS uuid),1,1)", orderID).Error; err != nil {
		t.Fatal(err)
	}
	var pid int
	if err := b.Raw("SELECT pg_backend_pid()").Scan(&pid).Error; err != nil {
		t.Fatal(err)
	}
	if err := b.Exec("SET LOCAL lock_timeout='5s'").Error; err != nil {
		t.Fatal(err)
	}
	result := make(chan error, 1)
	go func() {
		result <- b.Exec("INSERT INTO stock_movements(product_id,movement_date,type,quantity,unit_price) VALUES(1,CURRENT_DATE,'out',1,10)").Error
	}()
	waiting := false
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		var event string
		_ = db.Raw("SELECT COALESCE(wait_event_type,'') FROM pg_stat_activity WHERE pid=?", pid).Scan(&event).Error
		if event == "Lock" {
			waiting = true
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !waiting {
		a.Rollback()
		t.Fatal("writer did not reach the product lock")
	}
	if err := a.Commit().Error; err != nil {
		t.Fatal(err)
	}
	err := <-result
	var state interface{ SQLState() string }
	if err == nil || !errors.As(err, &state) || state.SQLState() != "23514" {
		t.Fatalf("waited writer missed committed reservation: %v", err)
	}
	b.Rollback()
	stock, err := services.AvailableProductStock(db, 1)
	if err != nil || !stock.IsZero() {
		t.Errorf("oversold while waiting: %s %v", stock, err)
	}
}

func TestPOSDecimalLineRoundingMatchesStoredTotal(t *testing.T) {
	db := storePostgres(t)
	seedOnlineStock(t, db, "3")
	if err := db.Exec("UPDATE products SET sale_price=0.10 WHERE id=1; INSERT INTO products(id,name,barcode,sale_price,is_active) VALUES(2,'Second','002',0.10,true); INSERT INTO stock_movements(product_id,movement_date,type,quantity,unit_price) VALUES(2,CURRENT_DATE,'in',3,0.10)").Error; err != nil {
		t.Fatal(err)
	}
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(func(c *gin.Context) { c.Set("user_id", uint(1)); c.Next() })
	r.POST("/sales", NewSaleHandler(db).Create)
	request := httptest.NewRequest("POST", "/sales", strings.NewReader(`{"payment_method":"cash","items":[{"product_id":1,"quantity":"0.15"},{"product_id":2,"quantity":"0.15"}]}`))
	request.Header.Set("Content-Type", "application/json")
	res := httptest.NewRecorder()
	r.ServeHTTP(res, request)
	if res.Code != 201 {
		t.Fatalf("sale failed: %s", res.Body.String())
	}
	var total, sum string
	db.Raw("SELECT total_amount::text FROM sales LIMIT 1").Scan(&total)
	db.Raw("SELECT SUM(line_total)::text FROM sale_items").Scan(&sum)
	if total != "0.04" || sum != total {
		t.Fatalf("decimal rounding mismatch: total=%s line_sum=%s", total, sum)
	}
}
