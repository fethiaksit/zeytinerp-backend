package models

import "time"

// ShortageItem is a purchase reminder; it must not change inventory.
type ShortageItem struct {
	ID          uint       `json:"id" gorm:"primaryKey"`
	ProductID   *uint      `json:"product_id" gorm:"index"`
	ProductName string     `json:"product_name" gorm:"not null"`
	Quantity    int64      `json:"quantity" gorm:"not null"`
	ReceivedQuantity int64 `json:"received_quantity" gorm:"not null;default:0"`
	Note        string     `json:"note" gorm:"not null;default:''"`
	Status      string     `json:"status" gorm:"not null;default:'pending'"`
	ReportedBy  string     `json:"reported_by" gorm:"not null;default:''"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
	ReceivedAt  *time.Time `json:"received_at"`
}
