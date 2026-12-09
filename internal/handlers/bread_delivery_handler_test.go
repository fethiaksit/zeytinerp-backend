package handlers

import (
    "bytes"
    "encoding/json"
    "net/http"
    "net/http/httptest"
    "testing"

    "github.com/gin-gonic/gin"
    "github.com/shopspring/decimal"

    "market-erp-backend/internal/middleware"
    "market-erp-backend/internal/models"
    "market-erp-backend/internal/services"
)

func TestBreadDeliveryCashierAndStockIntegration(t *testing.T) {
    db := newStockTestDB(t)
    bread := models.Product{Name: "Normal Ekmek", IsActive: true, PurchasePrice: decimal.NewFromInt(8)}
    other := models.Product{Name: "Kola", IsActive: true}
    if err := db.Create(&bread).Error; err != nil { t.Fatal(err) }
    if err := db.Create(&other).Error; err != nil { t.Fatal(err) }

    gin.SetMode(gin.TestMode)
    router := gin.New()
    api := router.Group("/api")
    api.Use(middleware.AuthRequired("bread-test"))
    handler := NewBreadDeliveryHandler(db)
    api.GET("/bread-deliveries", handler.List)
    api.PUT("/bread-deliveries/products/:id/price", middleware.RequireRole("admin", "cashier", "warehouse"), handler.UpdatePurchasePrice)
    api.GET("/bread-deliveries/products", handler.Products)
    api.POST("/bread-deliveries", middleware.RequireRole("admin", "cashier", "warehouse"), handler.Create)
    api.PUT("/bread-deliveries/:id", middleware.RequireRole("admin", "cashier", "warehouse"), handler.Update)
    api.DELETE("/bread-deliveries/:id", middleware.RequireRole("admin", "cashier", "warehouse"), handler.Delete)

    token := func(role string) string {
        user := models.User{Username: role, Role: role, IsActive: true}
        if err := db.Create(&user).Error; err != nil { t.Fatal(err) }
        jwt, err := services.GenerateJWT("bread-test", services.NewAuthClaims(user.ID, role, role))
        if err != nil { t.Fatal(err) }
        return jwt
    }
    cashierToken := token("cashier")
    viewerToken := token("viewer")
    call := func(method, path, bearer string, payload map[string]interface{}) *httptest.ResponseRecorder {
        var buf []byte
        if payload != nil {
            var err error
            buf, err = json.Marshal(payload)
            if err != nil { t.Fatal(err) }
        }
        req := httptest.NewRequest(method, path, bytes.NewReader(buf))
        req.Header.Set("Authorization", "Bearer "+bearer)
        req.Header.Set("Content-Type", "application/json")
        res := httptest.NewRecorder()
        router.ServeHTTP(res, req)
        return res
    }

    create := map[string]interface{}{"ProductID": bread.ID, "DeliveryDate": "2026-12-06", "Quantity": 20, "unit_price": "10.25", "Note": "Sabah"}
    if res := call(http.MethodPost, "/api/bread-deliveries", viewerToken, create); res.Code != http.StatusForbidden {
        t.Fatalf("viewer must not create, got %d", res.Code)
    }
    invalid := map[string]interface{}{"ProductID": other.ID, "DeliveryDate": "2026-12-06", "Quantity": 5}
    if res := call(http.MethodPost, "/api/bread-deliveries", cashierToken, invalid); res.Code != http.StatusBadRequest {
        t.Fatalf("non-bread product must be rejected, got %d body=%s", res.Code, res.Body.String())
    }
    res := call(http.MethodPost, "/api/bread-deliveries", cashierToken, create)
    if res.Code != http.StatusCreated { t.Fatalf("create failed: %d %s", res.Code, res.Body.String()) }
    var created struct { Data struct { ID uint } }
    if err := json.Unmarshal(res.Body.Bytes(), &created); err != nil { t.Fatal(err) }
    stock, err := services.ProductStock(db, bread.ID)
    if err != nil || !stock.Equal(decimal.NewFromInt(20)) { t.Fatalf("created stock: %s %v", stock, err) }

    change := map[string]interface{}{"Quantity": 14, "unit_price": "11.50", "Note": "Sayım düzeltmesi"}
    res = call(http.MethodPut, "/api/bread-deliveries/"+decimal.NewFromInt(int64(created.Data.ID)).String(), cashierToken, change)
    if res.Code != http.StatusOK { t.Fatalf("update failed: %d %s", res.Code, res.Body.String()) }
    stock, err = services.ProductStock(db, bread.ID)
    if err != nil || !stock.Equal(decimal.NewFromInt(14)) { t.Fatalf("updated stock: %s %v", stock, err) }

    res = call(http.MethodGet, "/api/bread-deliveries?date=2026-12-06", cashierToken, nil)
    if res.Code != http.StatusOK { t.Fatalf("list failed: %d", res.Code) }
    var listed struct { Data []struct { Quantity int64; Note string; UnitPrice decimal.Decimal `json:"unit_price"`; TotalAmount decimal.Decimal `json:"total_amount"` } }
    if err := json.Unmarshal(res.Body.Bytes(), &listed); err != nil { t.Fatal(err) }
    if len(listed.Data) != 1 || listed.Data[0].Quantity != 14 || listed.Data[0].Note != "Sayım düzeltmesi" || !listed.Data[0].UnitPrice.Equal(decimal.NewFromFloat(11.5)) || !listed.Data[0].TotalAmount.Equal(decimal.NewFromInt(161)) {
        t.Fatalf("unexpected list: %s", res.Body.String())
    }
    res = call(http.MethodGet, "/api/bread-deliveries/products", cashierToken, nil)
    var productList struct { Data []struct { ID uint } }
    if err := json.Unmarshal(res.Body.Bytes(), &productList); err != nil { t.Fatal(err) }
    if len(productList.Data) != 1 || productList.Data[0].ID != bread.ID {
        t.Fatalf("unexpected bread products: %s", res.Body.String())
    }
    pricePath := "/api/bread-deliveries/products/"+decimal.NewFromInt(int64(bread.ID)).String()+"/price"
    if res := call(http.MethodPut, pricePath, viewerToken, map[string]interface{}{"unit_price":"12.50"}); res.Code != http.StatusForbidden { t.Fatalf("viewer price change: %d", res.Code) }
    if res := call(http.MethodPut, pricePath, cashierToken, map[string]interface{}{"unit_price":"12.50"}); res.Code != http.StatusOK { t.Fatalf("price update: %d %s", res.Code, res.Body.String()) }
    if err := db.First(&bread, bread.ID).Error; err != nil || !bread.PurchasePrice.Equal(decimal.NewFromFloat(12.5)) { t.Fatalf("default price not saved: %v", err) }
    var oldReceipt models.StockMovement
    if err := db.First(&oldReceipt, created.Data.ID).Error; err != nil || !oldReceipt.UnitPrice.Equal(decimal.NewFromFloat(11.5)) { t.Fatalf("historical price changed: %v", err) }
    res = call(http.MethodPost, "/api/bread-deliveries", cashierToken, map[string]interface{}{"ProductID":bread.ID,"DeliveryDate":"2026-12-07","Quantity":2})
    if res.Code != http.StatusCreated { t.Fatalf("default price receipt: %d %s", res.Code, res.Body.String()) }
    var receipt struct { Data struct { Total decimal.Decimal `json:"total_amount"` } }
    if err := json.Unmarshal(res.Body.Bytes(), &receipt); err != nil || !receipt.Data.Total.Equal(decimal.NewFromInt(25)) { t.Fatalf("default total wrong: %s", res.Body.String()) }
    res = call(http.MethodPost, "/api/bread-deliveries", cashierToken, map[string]interface{}{"ProductID":bread.ID,"DeliveryDate":"2026-12-07","Quantity":3,"operation":"return"})
    if res.Code != http.StatusCreated { t.Fatalf("return: %d %s", res.Code, res.Body.String()) }
    var returned struct { Data struct { ID uint; Operation string; Total decimal.Decimal `json:"total_amount"` } }
    if err := json.Unmarshal(res.Body.Bytes(), &returned); err != nil || returned.Data.Operation != "return" || !returned.Data.Total.Equal(decimal.NewFromFloat(37.5)) { t.Fatalf("return response: %s", res.Body.String()) }
    stock, err = services.ProductStock(db, bread.ID)
    if err != nil || !stock.Equal(decimal.NewFromInt(13)) { t.Fatalf("return stock: %s %v", stock, err) }
    res = call(http.MethodPut, "/api/bread-deliveries/"+decimal.NewFromInt(int64(returned.Data.ID)).String(), cashierToken, map[string]interface{}{"Quantity":1})
    if res.Code != http.StatusOK { t.Fatalf("return edit: %d %s", res.Code, res.Body.String()) }
    stock, err = services.ProductStock(db, bread.ID)
    if err != nil || !stock.Equal(decimal.NewFromInt(15)) { t.Fatalf("edited return stock: %s %v", stock, err) }
    res = call(http.MethodGet, "/api/bread-deliveries?date=2026-12-07", cashierToken, nil)
    var daily struct { Data []struct { Operation string } }
    if err := json.Unmarshal(res.Body.Bytes(), &daily); err != nil || len(daily.Data) != 2 || daily.Data[0].Operation != "return" { t.Fatalf("daily return list: %s", res.Body.String()) }
    // A cashier cannot change a normal POS/warehouse stock movement through the bread endpoint.
    unrelated := models.StockMovement{ProductID: bread.ID, MovementDate: bread.CreatedAt, Type: "in", Quantity: decimal.NewFromInt(2), Note: "Normal stok"}
    if err := db.Create(&unrelated).Error; err != nil { t.Fatal(err) }
    res = call(http.MethodPut, "/api/bread-deliveries/"+decimal.NewFromInt(int64(unrelated.ID)).String(), cashierToken, change)
    if res.Code != http.StatusNotFound { t.Fatalf("unrelated movement must be protected, got %d", res.Code) }

    deliveryPath := "/api/bread-deliveries/"+decimal.NewFromInt(int64(created.Data.ID)).String()
    returnPath := "/api/bread-deliveries/"+decimal.NewFromInt(int64(returned.Data.ID)).String()
    unrelatedPath := "/api/bread-deliveries/"+decimal.NewFromInt(int64(unrelated.ID)).String()
    if res := call(http.MethodDelete, deliveryPath, viewerToken, nil); res.Code != http.StatusForbidden { t.Fatalf("viewer delete: %d", res.Code) }
    if res := call(http.MethodDelete, unrelatedPath, cashierToken, nil); res.Code != http.StatusNotFound { t.Fatalf("unrelated delete: %d", res.Code) }
    if res := call(http.MethodDelete, returnPath, cashierToken, nil); res.Code != http.StatusOK { t.Fatalf("return delete: %d %s", res.Code, res.Body.String()) }
    stock, err = services.ProductStock(db, bread.ID)
    if err != nil || !stock.Equal(decimal.NewFromInt(18)) { t.Fatalf("stock after deleting return: %s %v", stock, err) }
    if res := call(http.MethodDelete, deliveryPath, cashierToken, nil); res.Code != http.StatusOK { t.Fatalf("delivery delete: %d %s", res.Code, res.Body.String()) }
    stock, err = services.ProductStock(db, bread.ID)
    if err != nil || !stock.Equal(decimal.NewFromInt(4)) { t.Fatalf("stock after deleting delivery: %s %v", stock, err) }
    if res := call(http.MethodDelete, deliveryPath, cashierToken, nil); res.Code != http.StatusNotFound { t.Fatalf("repeat delete: %d", res.Code) }
    res = call(http.MethodGet, "/api/bread-deliveries?date=2026-12-06", cashierToken, nil)
    if err := json.Unmarshal(res.Body.Bytes(), &listed); err != nil || res.Code != http.StatusOK || len(listed.Data) != 0 { t.Fatalf("deleted delivery list: %s", res.Body.String()) }
    res = call(http.MethodGet, "/api/bread-deliveries?date=2026-12-07", cashierToken, nil)
    if err := json.Unmarshal(res.Body.Bytes(), &daily); err != nil || res.Code != http.StatusOK || len(daily.Data) != 1 || daily.Data[0].Operation != "delivery" { t.Fatalf("deleted return list: %s", res.Body.String()) }
}

func TestBreadProductLabel(t *testing.T) {
    for name, want := range map[string]string{
        "Normal Ekmek": "Normal Ekmek",
        "EKMEK": "Normal Ekmek",
        "Tam Buğday": "Tam Buğday",
        "Tam Buğday Ekmeği": "Tam Buğday",
        "TAM BUGDAY EKMEK": "Tam Buğday",
        "Tost Ekmeği": "",
        "Ekmek Kraker": "",
        "Çavdar Ekmeği": "",
    } {
        if got := breadProductLabel(models.Product{Name: name}); got != want {
            t.Errorf("%q: got %q, want %q", name, got, want)
        }
    }
}
