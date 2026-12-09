package handlers

import (
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"market-erp-backend/internal/models"
	"market-erp-backend/internal/services"
)

type StockCountHandler struct{ DB *gorm.DB }

func NewStockCountHandler(db *gorm.DB) *StockCountHandler {
	return &StockCountHandler{DB: db}
}

type stockCountEntry struct {
	ProductID            uint             `json:"product_id"`
	Barcode              string           `json:"barcode"`
	CountedQty           decimal.Decimal  `json:"counted_qty"`
	ExpectedCurrentStock *decimal.Decimal `json:"expected_current_stock,omitempty"`
	Note                 string           `json:"note"`
}

type stockCountRequest struct {
	Entries []stockCountEntry `json:"entries"`
}

type stockCountPreviewItem struct {
	ProductID      uint            `json:"product_id"`
	ProductName    string          `json:"product_name"`
	Barcode        string          `json:"barcode"`
	CurrentStock   decimal.Decimal `json:"current_stock"`
	ActiveReserved decimal.Decimal `json:"active_reserved"`
	CountedQty     decimal.Decimal `json:"counted_qty"`
	Diff           decimal.Decimal `json:"diff"`
	Status         string          `json:"status"`
	Error          string          `json:"error,omitempty"`
}

func resolveStockCountProduct(tx *gorm.DB, entry stockCountEntry, lock bool) (*models.Product, error) {
	var product models.Product
	q := tx
	if lock && tx.Dialector.Name() == "postgres" {
		q = q.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	if entry.ProductID > 0 {
		if err := q.First(&product, entry.ProductID).Error; err != nil {
			return nil, err
		}
		return &product, nil
	}
	barcode := strings.TrimSpace(entry.Barcode)
	if barcode == "" {
		return nil, errRequired("product_id or barcode")
	}
	if err := q.Where("barcode = ?", barcode).First(&product).Error; err != nil {
		return nil, err
	}
	return &product, nil
}

func activeOnlineReserved(tx *gorm.DB, productID uint) (decimal.Decimal, error) {
	if !centralStockEnabled(tx) {
		return decimal.Zero, nil
	}
	physical, err := services.ProductStock(tx, productID)
	if err != nil {
		return decimal.Zero, err
	}
	available, err := services.AvailableProductStock(tx, productID)
	if err != nil {
		return decimal.Zero, err
	}
	reserved := physical.Sub(available)
	if reserved.IsNegative() {
		return decimal.Zero, nil
	}
	return reserved, nil
}

func (h *StockCountHandler) Preview(c *gin.Context) {
	var req stockCountRequest
	if err := c.ShouldBindJSON(&req); err != nil || len(req.Entries) == 0 {
		fail(c, http.StatusBadRequest, "Sayım satırları gereklidir.")
		return
	}
	items := make([]stockCountPreviewItem, 0, len(req.Entries))
	for _, entry := range req.Entries {
		if entry.CountedQty.IsNegative() {
			items = append(items, stockCountPreviewItem{
				ProductID:  entry.ProductID,
				Barcode:    strings.TrimSpace(entry.Barcode),
				CountedQty: entry.CountedQty,
				Status:     "invalid",
				Error:      "Sayım miktarı negatif olamaz.",
			})
			continue
		}
		product, err := resolveStockCountProduct(h.DB, entry, false)
		if err != nil {
			items = append(items, stockCountPreviewItem{
				ProductID:  entry.ProductID,
				Barcode:    strings.TrimSpace(entry.Barcode),
				CountedQty: entry.CountedQty,
				Status:     "not_found",
				Error:      "Ürün bulunamadı.",
			})
			continue
		}
		physical, err := services.ProductStock(h.DB, product.ID)
		if err != nil {
			handleDBError(c, err)
			return
		}
		reserved, err := activeOnlineReserved(h.DB, product.ID)
		if err != nil {
			handleDBError(c, err)
			return
		}
		diff := entry.CountedQty.Sub(physical)
		status := "unchanged"
		errMsg := ""
		if entry.CountedQty.LessThan(reserved) {
			status = "blocked_reserved"
			errMsg = fmt.Sprintf("Aktif online rezervasyon (%s) altında sayım yapılamaz.", reserved.String())
		} else if !diff.IsZero() {
			status = "adjust"
		}
		barcodeStr := ""
		if product.Barcode != nil {
			barcodeStr = *product.Barcode
		}
		items = append(items, stockCountPreviewItem{
			ProductID:      product.ID,
			ProductName:    product.Name,
			Barcode:        barcodeStr,
			CurrentStock:   physical,
			ActiveReserved: reserved,
			CountedQty:     entry.CountedQty,
			Diff:           diff,
			Status:         status,
			Error:          errMsg,
		})
	}
	ok(c, gin.H{"items": items})
}

func (h *StockCountHandler) Commit(c *gin.Context) {
	var req stockCountRequest
	if err := c.ShouldBindJSON(&req); err != nil || len(req.Entries) == 0 {
		fail(c, http.StatusBadRequest, "Sayım satırları gereklidir.")
		return
	}
	actor := "system"
	if userEmail, exists := c.Get("userEmail"); exists {
		if s, valid := userEmail.(string); valid && strings.TrimSpace(s) != "" {
			actor = strings.TrimSpace(s)
		}
	} else if userID, exists := c.Get("userId"); exists {
		actor = fmt.Sprintf("user-%v", userID)
	}
	today := time.Now().Format("2006-01-02")
	parsedDate, _ := parseDate(today)

	var staleErr string
	var createdMovements []models.StockMovement
	err := h.DB.Transaction(func(tx *gorm.DB) error {
		for _, entry := range req.Entries {
			if entry.CountedQty.IsNegative() {
				return fmt.Errorf("sayım miktarı negatif olamaz")
			}
			product, err := resolveStockCountProduct(tx, entry, true)
			if err != nil {
				return err
			}
			physical, err := services.ProductStock(tx, product.ID)
			if err != nil {
				return err
			}
			if entry.ExpectedCurrentStock != nil && !physical.Equal(*entry.ExpectedCurrentStock) {
				staleErr = fmt.Sprintf("%s ürününde önizleme sonrası stok değişti (beklenen: %s, güncel: %s). Lütfen tekrar önizleyin.", product.Name, entry.ExpectedCurrentStock.String(), physical.String())
				return fmt.Errorf("%s", staleErr)
			}
			reserved, err := activeOnlineReserved(tx, product.ID)
			if err != nil {
				return err
			}
			if entry.CountedQty.LessThan(reserved) {
				return fmt.Errorf("%s ürünü için aktif rezervasyon (%s) altında sayım yapılamaz", product.Name, reserved.String())
			}
			diff := entry.CountedQty.Sub(physical)
			if diff.IsZero() {
				continue
			}
			note := strings.TrimSpace(entry.Note)
			if note == "" {
				note = "Fiziksel sayım düzeltmesi"
			}
			movement := models.StockMovement{
				ProductID:    product.ID,
				MovementDate: parsedDate,
				Type:         "correction",
				Quantity:     diff,
				UnitPrice:    decimal.Zero,
				Note:         fmt.Sprintf("SAYIM|%s|%s", actor, note),
			}
			if err := tx.Create(&movement).Error; err != nil {
				return err
			}
			createdMovements = append(createdMovements, movement)
		}
		return nil
	})
	if err != nil {
		if staleErr != "" {
			c.JSON(http.StatusConflict, gin.H{"success": false, "code": "STALE_STOCK_PREVIEW", "error": staleErr})
			return
		}
		fail(c, http.StatusBadRequest, err.Error())
		return
	}
	created(c, gin.H{"applied": len(createdMovements), "movements": createdMovements})
}

func (h *StockCountHandler) Summary(c *gin.Context) {
	var rows []struct {
		ProductID uint
		MoveCount int64
		Qty       decimal.Decimal
	}
	err := h.DB.Raw(`
		SELECT p.id AS product_id,
			COUNT(sm.id) AS move_count,
			COALESCE(SUM(CASE WHEN sm.type IN ('in','correction') THEN sm.quantity WHEN sm.type IN ('out','waste') THEN -sm.quantity ELSE 0 END), 0) AS qty
		FROM products p
		LEFT JOIN stock_movements sm ON sm.product_id = p.id
		GROUP BY p.id
	`).Scan(&rows).Error
	if err != nil {
		handleDBError(c, err)
		return
	}
	summary := gin.H{
		"total_products": len(rows),
		"positive_stock": 0,
		"zero_stock":     0,
		"negative_stock": 0,
		"no_movements":   0,
	}
	var pos, zero, neg, none int
	for _, r := range rows {
		if r.MoveCount == 0 {
			none++
			continue
		}
		if r.Qty.IsPositive() {
			pos++
		} else if r.Qty.IsNegative() {
			neg++
		} else {
			zero++
		}
	}
	summary["positive_stock"] = pos
	summary["zero_stock"] = zero
	summary["negative_stock"] = neg
	summary["no_movements"] = none

	var history []models.StockMovement
	h.DB.Preload("Product").Where("note LIKE ?", "SAYIM|%").Order("id desc").Limit(100).Find(&history)
	ok(c, gin.H{"summary": summary, "history": history})
}
