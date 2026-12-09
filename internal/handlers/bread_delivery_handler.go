package handlers

import (
    "errors"
    "net/http"
    "strings"
    "time"
    "unicode/utf8"

    "github.com/gin-gonic/gin"
    "github.com/shopspring/decimal"
    "gorm.io/gorm"

    "market-erp-backend/internal/models"
)

// Only stock movements created by this feature can be edited here.
// POS sales and ordinary inventory movements stay untouched.
const breadDeliveryPrefix = "EKMEK_GIRISI|"
const breadReturnPrefix = "EKMEK_IADE|"

type BreadDeliveryHandler struct { DB *gorm.DB }

type breadDeliveryInput struct {
    ProductID uint
    Operation string `json:"operation"`
    DeliveryDate string
    Quantity int64
    UnitPrice *decimal.Decimal `json:"unit_price"`
    Note string
}

func NewBreadDeliveryHandler(db *gorm.DB) *BreadDeliveryHandler {
    return &BreadDeliveryHandler{DB: db}
}

// Match known product names, not every product containing the word ekmek.
func breadProductLabel(p models.Product) string {
    name := strings.Join(strings.Fields(strings.ToLower(p.Name)), " ")
    name = strings.NewReplacer("ğ", "g", "ı", "i", "ü", "u", "ş", "s", "ö", "o", "ç", "c").Replace(name)
    switch name {
    case "normal ekmek", "ekmek", "beyaz ekmek":
        return "Normal Ekmek"
    case "tam bugday", "tam bugday ekmek", "tam bugday ekmegi":
        return "Tam Buğday"
    default:
        return ""
    }
}

func isBreadProduct(p models.Product) bool {
    return breadProductLabel(p) != ""
}

func breadDeliveryResponse(row models.StockMovement) gin.H {
    operation, prefix := "delivery", breadDeliveryPrefix
    if row.Type == "out" { operation, prefix = "return", breadReturnPrefix }
    return gin.H{
        "operation": operation,
        "id": row.ID,
        "product_id": row.ProductID,
        "product_name": row.Product.Name,
        "delivery_date": row.MovementDate.Format("2006-01-02"),
        "quantity": row.Quantity.IntPart(),
        "unit_price": row.UnitPrice,
        "total_amount": row.UnitPrice.Mul(row.Quantity),
        "note": strings.TrimPrefix(row.Note, prefix),
        "created_at": row.CreatedAt,
    }
}

func validateBreadDeliveryInput(req breadDeliveryInput, requireProduct bool) (time.Time, string, error) {
    if requireProduct && req.ProductID == 0 {
        return time.Time{}, "", errors.New("Ekmek ürünü seçiniz.")
    }
    if req.Quantity < 1 || req.Quantity > 100000 {
        return time.Time{}, "", errors.New("Adet 1 ile 100000 arasında olmalıdır.")
    }
    if req.UnitPrice != nil && (req.UnitPrice.IsNegative() || req.UnitPrice.GreaterThan(decimal.NewFromInt(9999999999)) || !req.UnitPrice.Equal(req.UnitPrice.Round(2))) {
        return time.Time{}, "", errors.New("Birim alış fiyatı negatif olamaz ve en fazla iki ondalık basamak içerebilir.")
    }
    note := strings.TrimSpace(req.Note)
    if utf8.RuneCountInString(note) > 300 {
        return time.Time{}, "", errors.New("Not en fazla 300 karakter olabilir.")
    }
    if req.DeliveryDate == "" {
        if requireProduct {
            return time.Time{}, "", errors.New("Teslimat tarihi zorunludur.")
        }
        return time.Time{}, note, nil
    }
    date, err := time.Parse("2006-01-02", req.DeliveryDate)
    if err != nil {
        return time.Time{}, "", errors.New("Tarih YYYY-AA-GG biçiminde olmalıdır.")
    }
    return date, note, nil
}

func (h *BreadDeliveryHandler) Products(c *gin.Context) {
    var all []models.Product
    if err := h.DB.Where("is_active = ?", true).Order("name asc").Find(&all).Error; err != nil {
        handleDBError(c, err)
        return
    }
    products := make([]gin.H, 0, 2)
    for _, label := range []string{"Normal Ekmek", "Tam Buğday"} {
        var matches []models.Product
        for _, p := range all {
            if breadProductLabel(p) == label {
                matches = append(matches, p)
            }
        }
        // Never choose an arbitrary stock item when multiple products match.
        if len(matches) == 1 {
            products = append(products, gin.H{"id": matches[0].ID, "name": label, "purchase_price": matches[0].PurchasePrice})
        } else if len(matches) > 1 {
            // Prefer a unique exact display-name match.
            var exact []models.Product
            for _, p := range matches {
                if strings.EqualFold(strings.TrimSpace(p.Name), label) {
                    exact = append(exact, p)
                }
            }
            if len(exact) == 1 {
                products = append(products, gin.H{"id": exact[0].ID, "name": label, "purchase_price": exact[0].PurchasePrice})
            }
        }
    }
    ok(c, products)
}

// UpdatePurchasePrice changes the default for future receipts, not historical movements.
func (h *BreadDeliveryHandler) UpdatePurchasePrice(c *gin.Context) {
    id, valid := parseID(c)
    if !valid { return }
    var req struct {
        UnitPrice *decimal.Decimal `json:"unit_price"`
    }
    if err := c.ShouldBindJSON(&req); err != nil || req.UnitPrice == nil {
        fail(c, http.StatusBadRequest, "Birim alış fiyatı zorunludur.")
        return
    }
    if req.UnitPrice.LessThanOrEqual(decimal.Zero) || req.UnitPrice.GreaterThan(decimal.NewFromInt(9999999999)) || !req.UnitPrice.Equal(req.UnitPrice.Round(2)) {
        fail(c, http.StatusBadRequest, "Pozitif ve en fazla iki ondalık basamaklı bir fiyat giriniz.")
        return
    }
    var product models.Product
    if err := h.DB.First(&product, id).Error; err != nil {
        handleDBError(c, err)
        return
    }
    if !product.IsActive || !isBreadProduct(product) {
        fail(c, http.StatusBadRequest, "Yalnızca aktif ekmek ürünlerinin fiyatı değiştirilebilir.")
        return
    }
    if err := h.DB.Model(&product).Update("purchase_price", *req.UnitPrice).Error; err != nil {
        handleDBError(c, err)
        return
    }
    ok(c, gin.H{"id": product.ID, "name": breadProductLabel(product), "purchase_price": *req.UnitPrice})
}

func (h *BreadDeliveryHandler) List(c *gin.Context) {
    date := c.Query("date")
    if date == "" {
        date = time.Now().Format("2006-01-02")
    }
    parsedDay, err := time.Parse("2006-01-02", date)
    if err != nil {
        fail(c, http.StatusBadRequest, "Geçersiz tarih.")
        return
    }
    nextDay := parsedDay.AddDate(0, 0, 1).Format("2006-01-02")

    var rows []models.StockMovement
    if err := h.DB.Preload("Product").
        Where("movement_date >= ? AND movement_date < ? AND ((type = ? AND substr(note, 1, ?) = ?) OR (type = ? AND substr(note, 1, ?) = ?))", date, nextDay, "in", len(breadDeliveryPrefix), breadDeliveryPrefix, "out", len(breadReturnPrefix), breadReturnPrefix).
        Order("id desc").Find(&rows).Error; err != nil {
        handleDBError(c, err)
        return
    }
    result := make([]gin.H, 0, len(rows))
    for _, row := range rows {
        result = append(result, breadDeliveryResponse(row))
    }
    ok(c, result)
}

func (h *BreadDeliveryHandler) Create(c *gin.Context) {
    var req breadDeliveryInput
    if err := c.ShouldBindJSON(&req); err != nil {
        fail(c, http.StatusBadRequest, "Teslimat bilgileri okunamadı.")
        return
    }
    date, note, err := validateBreadDeliveryInput(req, true)
    if err != nil {
        fail(c, http.StatusBadRequest, err.Error())
        return
    }
    var product models.Product
    if err := h.DB.First(&product, req.ProductID).Error; err != nil {
        fail(c, http.StatusBadRequest, "Ürün bulunamadı.")
        return
    }
    if !product.IsActive || !isBreadProduct(product) {
        fail(c, http.StatusBadRequest, "Yalnızca aktif ekmek ürünlerine giriş yapılabilir.")
        return
    }
    unitPrice := product.PurchasePrice
    if req.UnitPrice != nil {
        unitPrice = *req.UnitPrice
    }
    if unitPrice.LessThanOrEqual(decimal.Zero) {
        fail(c, http.StatusBadRequest, "Önce ekmeğin alış fiyatını belirleyiniz.")
        return
    }
    movementType, prefix := "in", breadDeliveryPrefix
    switch req.Operation {
    case "", "delivery":
    case "return": movementType, prefix = "out", breadReturnPrefix
    default:
        fail(c, http.StatusBadRequest, "Geçersiz ekmek işlem türü.")
        return
    }
    movement := models.StockMovement{
        ProductID: product.ID,
        MovementDate: date,
        Type: movementType,
        Quantity: decimal.NewFromInt(req.Quantity),
        UnitPrice: unitPrice,
        Note: prefix + note,
    }
    if err := h.DB.Create(&movement).Error; err != nil {
        handleDBError(c, err)
        return
    }
    movement.Product = product
    created(c, breadDeliveryResponse(movement))
}

func (h *BreadDeliveryHandler) Update(c *gin.Context) {
    id, valid := parseID(c)
    if !valid {
        return
    }
    var req breadDeliveryInput
    if err := c.ShouldBindJSON(&req); err != nil {
        fail(c, http.StatusBadRequest, "Düzeltme bilgileri okunamadı.")
        return
    }
    _, note, err := validateBreadDeliveryInput(req, false)
    if err != nil {
        fail(c, http.StatusBadRequest, err.Error())
        return
    }

    var movement models.StockMovement
    err = h.DB.Transaction(func(tx *gorm.DB) error {
        if err := tx.Preload("Product").Where("id = ? AND ((type = ? AND substr(note, 1, ?) = ?) OR (type = ? AND substr(note, 1, ?) = ?))", id, "in", len(breadDeliveryPrefix), breadDeliveryPrefix, "out", len(breadReturnPrefix), breadReturnPrefix).
            First(&movement).Error; err != nil {
            return err
        }
        prefix := breadDeliveryPrefix
        if movement.Type == "out" { prefix = breadReturnPrefix }
        if req.UnitPrice != nil {
            movement.UnitPrice = *req.UnitPrice
        }
        if err := tx.Model(&movement).Updates(map[string]interface{}{
            "quantity": decimal.NewFromInt(req.Quantity),
            "note": prefix + note,
            "unit_price": movement.UnitPrice,
        }).Error; err != nil {
            return err
        }
        movement.Quantity = decimal.NewFromInt(req.Quantity)
        movement.Note = prefix + note
        return nil
    })
    if errors.Is(err, gorm.ErrRecordNotFound) {
        fail(c, http.StatusNotFound, "Ekmek teslimat kaydı bulunamadı.")
        return
    }
    if err != nil {
        handleDBError(c, err)
        return
    }
    ok(c, breadDeliveryResponse(movement))
}

// Delete removes only movements created by the bread entry/return feature.
func (h *BreadDeliveryHandler) Delete(c *gin.Context) {
    id, valid := parseID(c)
    if !valid { return }

    result := h.DB.Where("id = ? AND ((type = ? AND substr(note, 1, ?) = ?) OR (type = ? AND substr(note, 1, ?) = ?))",
        id, "in", len(breadDeliveryPrefix), breadDeliveryPrefix, "out", len(breadReturnPrefix), breadReturnPrefix).
        Delete(&models.StockMovement{})
    if result.Error != nil {
        handleDBError(c, result.Error)
        return
    }
    if result.RowsAffected == 0 {
        fail(c, http.StatusNotFound, "Ekmek kaydı bulunamadı.")
        return
    }
    ok(c, gin.H{"id": id, "deleted": true})
}
