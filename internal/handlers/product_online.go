package handlers

import (
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"market-erp-backend/internal/models"
)

var errOnlineInput = errors.New("invalid online product settings")
var percentPattern = regexp.MustCompile(`^-?[0-9]{1,4}(\.[0-9]{1,2})?$`)

type onlineProductRequest struct {
	IsOnlineActive    *bool      `json:"is_online_active"`
	IsCampaign        *bool      `json:"is_campaign"`
	CampaignPrice     *string    `json:"campaign_price"`
	CampaignStartAt   *time.Time `json:"campaign_start_at"`
	CampaignEndAt     *time.Time `json:"campaign_end_at"`
	OnlineDescription string     `json:"online_description"`
	OnlineSortOrder   int        `json:"online_sort_order"`
}

func (h *ProductHandler) UpdateOnline(c *gin.Context) {
	id, ok := parseID(c)
	if !ok {
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 65536)
	var req onlineProductRequest
	if c.ShouldBindJSON(&req) != nil || req.IsOnlineActive == nil || req.IsCampaign == nil || len(req.OnlineDescription) > 10000 || req.OnlineSortOrder < -1000000 || req.OnlineSortOrder > 1000000 || (req.CampaignStartAt != nil && req.CampaignEndAt != nil && !req.CampaignStartAt.Before(*req.CampaignEndAt)) {
		fail(c, 400, errOnlineInput.Error())
		return
	}
	var campaign *decimal.Decimal
	if req.CampaignPrice != nil && *req.CampaignPrice != "" {
		raw := *req.CampaignPrice
		if len(raw) > 13 || !storePriceFilterPattern.MatchString(raw) {
			fail(c, 400, errOnlineInput.Error())
			return
		}
		v, err := decimal.NewFromString(raw)
		if err != nil || !v.IsPositive() {
			fail(c, 400, errOnlineInput.Error())
			return
		}
		campaign = &v
	}
	err := h.DB.WithContext(c.Request.Context()).Transaction(func(tx *gorm.DB) error {
		var p models.Product
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&p, id).Error; err != nil {
			return err
		}
		if *req.IsCampaign && (campaign == nil || !campaign.LessThan(p.SalePrice)) {
			return errOnlineInput
		}
		return tx.Model(&p).Updates(map[string]any{"is_online_active": *req.IsOnlineActive, "is_campaign": *req.IsCampaign, "campaign_price": campaign, "campaign_start_at": req.CampaignStartAt, "campaign_end_at": req.CampaignEndAt, "online_description": req.OnlineDescription, "online_sort_order": req.OnlineSortOrder, "updated_at": time.Now()}).Error
	})
	if onlineManagementError(c, err) {
		return
	}
	c.JSON(200, gin.H{"success": true})
}

type bulkOnlineRequest struct {
	IDs      []uint `json:"ids"`
	Category string `json:"category"`
	Action   string `json:"action"`
	Percent  string `json:"percent"`
	DryRun   bool   `json:"dry_run"`
}

func (h *ProductHandler) BulkOnline(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 65536)
	var req bulkOnlineRequest
	if c.ShouldBindJSON(&req) != nil || len(req.IDs) > 5000 || len(req.Category) > 200 || (len(req.IDs) == 0) == (strings.TrimSpace(req.Category) == "") {
		fail(c, 400, "select product IDs or one category")
		return
	}
	seen := map[uint]bool{}
	for _, id := range req.IDs {
		if id == 0 || seen[id] {
			fail(c, 400, "invalid product IDs")
			return
		}
		seen[id] = true
	}
	var factor decimal.Decimal
	switch req.Action {
	case "publish", "unpublish":
	case "price_percent":
		if len(req.Percent) > 8 || !percentPattern.MatchString(req.Percent) {
			fail(c, 400, "invalid percentage")
			return
		}
		v, err := decimal.NewFromString(req.Percent)
		if err != nil || v.LessThanOrEqual(decimal.NewFromInt(-100)) || v.GreaterThan(decimal.NewFromInt(1000)) {
			fail(c, 400, "percentage must be greater than -100 and at most 1000")
			return
		}
		factor = decimal.NewFromInt(1).Add(v.Div(decimal.NewFromInt(100)))
	default:
		fail(c, 400, "invalid bulk action")
		return
	}
	type previewRow struct {
		ID     uint   `json:"id"`
		Name   string `json:"name"`
		Before string `json:"before"`
		After  string `json:"after"`
	}
	preview := []previewRow{}
	count := 0
	err := h.DB.WithContext(c.Request.Context()).Transaction(func(tx *gorm.DB) error {
		q := tx.Order("id ASC").Clauses(clause.Locking{Strength: "UPDATE"})
		if len(req.IDs) > 0 {
			q = q.Where("id IN ?", req.IDs)
		} else {
			q = q.Where("category = ?", req.Category)
		}
		var products []models.Product
		if err := q.Limit(5001).Find(&products).Error; err != nil {
			return err
		}
		if len(products) > 5000 {
			return errOnlineInput
		}
		if len(products) == 0 || (len(req.IDs) > 0 && len(products) != len(req.IDs)) {
			return gorm.ErrRecordNotFound
		}
		for _, p := range products {
			updates := map[string]any{"updated_at": time.Now()}
			before, after := "offline", "online"
			if p.IsOnlineActive {
				before = "online"
			}
			if req.Action == "price_percent" {
				next := p.SalePrice.Mul(factor).Round(2)
				if !next.IsPositive() || next.GreaterThan(decimal.RequireFromString("9999999999.99")) || (p.IsCampaign && p.CampaignPrice != nil && !p.CampaignPrice.LessThan(next)) {
					return errOnlineInput
				}
				updates["sale_price"] = next
				before = p.SalePrice.StringFixed(2)
				after = next.StringFixed(2)
			} else {
				online := req.Action == "publish"
				updates["is_online_active"] = online
				if !online {
					after = "offline"
				}
			}
			if len(preview) < 20 {
				preview = append(preview, previewRow{p.ID, p.Name, before, after})
			}
			if !req.DryRun {
				if err := tx.Model(&models.Product{}).Where("id = ?", p.ID).Updates(updates).Error; err != nil {
					return err
				}
			}
		}
		count = len(products)
		return nil
	})
	if onlineManagementError(c, err) {
		return
	}
	c.JSON(200, gin.H{"success": true, "data": gin.H{"count": count, "dry_run": req.DryRun, "preview": preview}})
}

func onlineManagementError(c *gin.Context, err error) bool {
	if err == nil {
		return false
	}
	switch {
	case errors.Is(err, errOnlineInput):
		fail(c, 400, errOnlineInput.Error())
	case errors.Is(err, gorm.ErrRecordNotFound):
		fail(c, 404, "product target not found")
	default:
		fail(c, 503, "product management unavailable")
	}
	return true
}
