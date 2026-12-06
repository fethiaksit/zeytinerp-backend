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

type BreadDeliveryHandler struct { DB *gorm.DB }

type breadDeliveryInput struct {
    ProductID uint
    DeliveryDate string
    Quantity int64
    Note string
}

func NewBreadDeliveryHandler(db *gorm.DB) *BreadDeliveryHandler {
    return &BreadDeliveryHandler{DB: db}
}

func isBreadProduct(p models.Product) bool {
    name := strings.ToLower(strings.TrimSpace(p.Name))
    for _, word := range []string{"ekmek", "somun", "francala"} {
        if strings.Contains(name, word) {
            return true
        }
    }
    return false
}

func breadDeliveryResponse(row models.StockMovement) gin.H {
    return gin.H{
        "id": row.ID,
        "product_id": row.ProductID,
        "product_name": row.Product.Name,
        "delivery_date": row.MovementDate.Format("2006-01-02"),
        "quantity": row.Quantity.IntPart(),
        "note": strings.TrimPrefix(row.Note, breadDeliveryPrefix),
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
    products := make([]gin.H, 0)
    for _, p := range all {
        if isBreadProduct(p) {
            products = append(products, gin.H{"id": p.ID, "name": p.Name})
        }
    }
    ok(c, products)
}

func (h *BreadDeliveryHandler) List(c *gin.Context) {
    date := c.Query("date")
    if date == "" {
        date = time.Now().Format("2006-01-02")
    }
    if _, err := time.Parse("2006-01-02", date); err != nil {
        fail(c, http.StatusBadRequest, "Geçersiz tarih.")
        return
    }

    var rows []models.StockMovement
    if err := h.DB.Preload("Product").
        Where("movement_date >= ? AND movement_date < ? AND type = ? AND note LIKE ?", date, func() string { d, _ := time.Parse("2006-01-02", date); return d.AddDate(0, 0, 1).Format("2006-01-02") }(), "in", breadDeliveryPrefix+"%").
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
    movement := models.StockMovement{
        ProductID: product.ID,
        MovementDate: date,
        Type: "in",
        Quantity: decimal.NewFromInt(req.Quantity),
        UnitPrice: product.PurchasePrice,
        Note: breadDeliveryPrefix + note,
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
        if err := tx.Preload("Product").Where("id = ? AND type = ? AND note LIKE ?", id, "in", breadDeliveryPrefix+"%").
            First(&movement).Error; err != nil {
            return err
        }
        if err := tx.Model(&movement).Updates(map[string]interface{}{
            "quantity": decimal.NewFromInt(req.Quantity),
            "note": breadDeliveryPrefix + note,
        }).Error; err != nil {
            return err
        }
        movement.Quantity = decimal.NewFromInt(req.Quantity)
        movement.Note = breadDeliveryPrefix + note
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
