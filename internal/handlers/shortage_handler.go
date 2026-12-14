package handlers

import (
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"market-erp-backend/internal/models"
)

type ShortageHandler struct{ DB *gorm.DB }

func NewShortageHandler(db *gorm.DB) *ShortageHandler { return &ShortageHandler{DB: db} }

type shortageInput struct {
	ProductID   *uint  `json:"product_id"`
	ProductName string `json:"product_name"`
	Quantity    int64  `json:"quantity"`
	Note        string `json:"note"`
}

func (h *ShortageHandler) validatedInput(req shortageInput) (*uint, string, string, error) {
	name := strings.TrimSpace(req.ProductName)
	note := strings.TrimSpace(req.Note)
	if req.Quantity < 1 || req.Quantity > 100000 {
		return nil, "", "", errors.New("Adet 1 ile 100000 arasında olmalıdır.")
	}
	if utf8.RuneCountInString(note) > 300 {
		return nil, "", "", errors.New("Not en fazla 300 karakter olabilir.")
	}
	if req.ProductID != nil {
		if *req.ProductID == 0 {
			return nil, "", "", errors.New("Geçersiz ürün.")
		}
		var product models.Product
		if err := h.DB.First(&product, *req.ProductID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, "", "", errors.New("Seçilen ürün bulunamadı.")
			}
			return nil, "", "", err
		}
		if !product.IsActive {
			return nil, "", "", errors.New("Pasif ürün eksik listesine eklenemez.")
		}
		name = strings.TrimSpace(product.Name)
	}
	if name == "" || utf8.RuneCountInString(name) > 200 {
		return nil, "", "", errors.New("Ürün adı 1 ile 200 karakter arasında olmalıdır.")
	}
	return req.ProductID, name, note, nil
}

// By default show only actionable items. The history is available through status=received.
func (h *ShortageHandler) List(c *gin.Context) {
	status := strings.TrimSpace(c.DefaultQuery("status", "active"))
	q := h.DB.Model(&models.ShortageItem{})
	switch status {
	case "active":
		q = q.Where("status IN ?", []string{"pending", "ordered"})
	case "pending", "ordered", "received":
		q = q.Where("status = ?", status)
	case "all":
		// Include history, limited to prevent unbounded responses.
	default:
		fail(c, http.StatusBadRequest, "Geçersiz durum filtresi.")
		return
	}
	var rows []models.ShortageItem
	if err := q.Order("created_at DESC, id DESC").Limit(500).Find(&rows).Error; err != nil {
		handleDBError(c, err)
		return
	}
	ok(c, rows)
}

// Search matches registered products by name or barcode; manual entries are also allowed.
func (h *ShortageHandler) SearchProducts(c *gin.Context) {
	term := strings.TrimSpace(c.Query("q"))
	if utf8.RuneCountInString(term) < 2 {
		ok(c, []gin.H{})
		return
	}
	if utf8.RuneCountInString(term) > 100 {
		fail(c, http.StatusBadRequest, "Arama çok uzun.")
		return
	}
	like := "%" + strings.ToLower(term) + "%"
	var products []models.Product
	if err := h.DB.Where("is_active = ? AND (LOWER(name) LIKE ? OR barcode LIKE ?)", true, like, "%"+term+"%").
		Order("name ASC").Limit(12).Find(&products).Error; err != nil {
		handleDBError(c, err)
		return
	}
	result := make([]gin.H, 0, len(products))
	for _, p := range products {
		result = append(result, gin.H{"id": p.ID, "name": p.Name, "barcode": p.Barcode})
	}
	ok(c, result)
}

func (h *ShortageHandler) Create(c *gin.Context) {
	var req shortageInput
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "Ürün bilgileri okunamadı.")
		return
	}
	productID, name, note, err := h.validatedInput(req)
	if err != nil {
		fail(c, http.StatusBadRequest, err.Error())
		return
	}
	reporter := c.GetString("username")
	if utf8.RuneCountInString(reporter) > 100 {
		reporter = ""
	}
	item := models.ShortageItem{
		ProductID: productID, ProductName: name, Quantity: req.Quantity,
		Note: note, Status: "pending", ReportedBy: reporter,
	}
	if err := h.DB.Create(&item).Error; err != nil {
		handleDBError(c, err)
		return
	}
	created(c, item)
}

func (h *ShortageHandler) Update(c *gin.Context) {
	id, valid := parseID(c)
	if !valid {
		return
	}
	var req shortageInput
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "Ürün bilgileri okunamadı.")
		return
	}
	productID, name, note, err := h.validatedInput(req)
	if err != nil {
		fail(c, http.StatusBadRequest, err.Error())
		return
	}
	var item models.ShortageItem
	if err := h.DB.First(&item, id).Error; err != nil {
		handleDBError(c, err)
		return
	}
	if req.Quantity <= item.ReceivedQuantity || item.Status == "received" {
		fail(c, http.StatusConflict, "İstenen adet gelen adetten büyük olmalıdır; tamamlanan kaydı önce tekrar açın.")
		return
	}
	result := h.DB.Model(&item).Where("received_quantity = ? AND status = ?", item.ReceivedQuantity, item.Status).Updates(map[string]interface{}{
		"product_id": productID, "product_name": name, "quantity": req.Quantity,
		"note": note, "updated_at": time.Now(),
	})
	if result.Error != nil { handleDBError(c, result.Error); return }
	if result.RowsAffected == 0 { fail(c, http.StatusConflict, "Kayıt değişti, yenileyip tekrar deneyin."); return }
	if err := h.DB.First(&item, id).Error; err != nil {
		handleDBError(c, err)
		return
	}
	ok(c, item)
}

func (h *ShortageHandler) SetStatus(c *gin.Context) {
	id, valid := parseID(c)
	if !valid {
		return
	}
	var req struct {
		Status string `json:"status"`
		ReceivedQuantity *int64 `json:"received_quantity"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "Durum bilgisi okunamadı.")
		return
	}
	if req.Status != "pending" && req.Status != "ordered" && req.Status != "received" {
		fail(c, http.StatusBadRequest, "Geçersiz eksik ürün durumu.")
		return
	}
	var item models.ShortageItem
	if err := h.DB.First(&item, id).Error; err != nil {
		handleDBError(c, err)
		return
	}
	received := item.ReceivedQuantity
	status := req.Status
	if req.ReceivedQuantity != nil {
		if req.Status != "received" || *req.ReceivedQuantity < 1 || item.Status == "received" || *req.ReceivedQuantity > item.Quantity - received {
			fail(c, http.StatusBadRequest, "Gelen adet 1 ile kalan adet arasında olmalıdır.")
			return
		}
		received += *req.ReceivedQuantity
	} else if status == "received" {
		fail(c, http.StatusBadRequest, "Gelen adet zorunludur.")
		return
	} else if item.Status == "received" {
		// Explicit reopening resets the completed receipt count.
		received = 0
	}
	var receivedAt *time.Time
	if received == item.Quantity {
		status = "received"
		now := time.Now()
		receivedAt = &now
	} else if req.Status == "received" {
		status = "ordered"
	}
	result := h.DB.Model(&item).Where("received_quantity = ? AND status = ? AND quantity = ?", item.ReceivedQuantity, item.Status, item.Quantity).Updates(map[string]interface{}{
		"status": status, "received_quantity": received, "received_at": receivedAt, "updated_at": time.Now(),
	})
	if result.Error != nil { handleDBError(c, result.Error); return }
	if result.RowsAffected == 0 { fail(c, http.StatusConflict, "Kayıt değişti, yenileyip tekrar deneyin."); return }
	item = models.ShortageItem{}
	if err := h.DB.First(&item, id).Error; err != nil {
		handleDBError(c, err)
		return
	}
	// Marking an item received does not alter stock. Inventory receipts are separate.
	ok(c, item)
}

func (h *ShortageHandler) Delete(c *gin.Context) {
	id, valid := parseID(c)
	if !valid {
		return
	}
	result := h.DB.Delete(&models.ShortageItem{}, id)
	if result.Error != nil {
		handleDBError(c, result.Error)
		return
	}
	if result.RowsAffected == 0 {
		fail(c, http.StatusNotFound, "Eksik ürün kaydı bulunamadı.")
		return
	}
	ok(c, gin.H{"deleted": true})
}
