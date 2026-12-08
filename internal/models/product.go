package models

import (
	"time"

	"github.com/shopspring/decimal"
)

type Product struct {
	ID                uint             `json:"id" gorm:"primaryKey"`
	Name              string           `json:"name" gorm:"not null"`
	Barcode           *string          `json:"barcode" gorm:"uniqueIndex"`
	Category          string           `json:"category" gorm:"default:''"`
	Brand             string           `json:"brand" gorm:"default:''"`
	Description       string           `json:"description" gorm:"default:''"`
	ImageURL          string           `json:"image_url" gorm:"default:''"`
	ImageSourceURL    string           `json:"image_source_url" gorm:"default:''"`
	IsBestseller      bool             `json:"is_bestseller" gorm:"not null;default:false"`
	BestsellerOrder   int              `json:"bestseller_order" gorm:"not null;default:0"`
	PurchasePrice     decimal.Decimal  `json:"purchase_price" gorm:"type:numeric(12,2);not null;default:0"`
	SalePrice         decimal.Decimal  `json:"sale_price" gorm:"type:numeric(12,2);not null;default:0"`
	CriticalStock     decimal.Decimal  `json:"critical_stock" gorm:"type:numeric(12,2);not null;default:0"`
	IsActive          bool             `json:"is_active" gorm:"not null;default:true"`
	IsOnlineActive    bool             `json:"is_online_active" gorm:"not null;default:true"`
	IsCampaign        bool             `json:"is_campaign" gorm:"not null;default:false"`
	CampaignPrice     *decimal.Decimal `json:"campaign_price" gorm:"type:numeric(12,2)"`
	CampaignStartAt   *time.Time       `json:"campaign_start_at"`
	CampaignEndAt     *time.Time       `json:"campaign_end_at"`
	OnlineDescription string           `json:"online_description" gorm:"not null;default:''"`
	OnlineSortOrder   int              `json:"online_sort_order" gorm:"not null;default:0"`
	CreatedAt         time.Time        `json:"created_at"`
	UpdatedAt         time.Time        `json:"updated_at"`
}
