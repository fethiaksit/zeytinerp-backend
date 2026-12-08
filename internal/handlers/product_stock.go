package handlers

import (
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"market-erp-backend/internal/services"
	"os"
)

func centralStockEnabled(db *gorm.DB) bool {
	return os.Getenv("ERP_STORE_ENABLED") == "true" && db.Dialector.Name() == "postgres"
}
func retailProductStock(db *gorm.DB, id uint) (decimal.Decimal, error) {
	if centralStockEnabled(db) {
		return services.AvailableProductStock(db, id)
	}
	return services.ProductStock(db, id)
}

// Fetch all displayed/locked products' balances in one query, not one query per row.
func retailStockMap(db *gorm.DB, ids []uint) (map[uint]decimal.Decimal, error) {
	stocks := map[uint]decimal.Decimal{}
	if len(ids) == 0 {
		return stocks, nil
	}
	expression := `COALESCE(SUM(CASE WHEN sm.type IN ('in','correction') THEN sm.quantity WHEN sm.type IN ('out','waste') THEN -sm.quantity ELSE 0 END),0)`
	if centralStockEnabled(db) {
		expression += ` - COALESCE((SELECT SUM(r.quantity) FROM online_reservations r WHERE r.product_id=p.id AND r.status='active'),0)`
	}
	var rows []struct {
		ProductID uint
		Stock     decimal.Decimal
	}
	err := db.Raw(`SELECT p.id AS product_id,`+expression+` AS stock FROM products p LEFT JOIN stock_movements sm ON sm.product_id=p.id WHERE p.id IN ? GROUP BY p.id`, ids).Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		stocks[row.ProductID] = row.Stock
	}
	return stocks, nil
}
