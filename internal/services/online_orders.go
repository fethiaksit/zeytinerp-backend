package services

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/logger"
	"market-erp-backend/internal/models"
)

var (
	ErrOnlineStock        = errors.New("insufficient central stock")
	ErrOnlineIdempotency  = errors.New("idempotency key belongs to a different request")
	ErrOnlinePriceChanged = errors.New("central price changed")
	ErrOnlineInvalid      = errors.New("invalid central order")
	ErrOnlineNotFound     = errors.New("central order not found")
	ErrOnlineTransition   = errors.New("invalid central order transition")
	onlineKeyPattern      = regexp.MustCompile(`^[A-Za-z0-9_.:-]{16,128}$`)
	legacyOrderPattern    = regexp.MustCompile(`^[0-9a-f]{24}$`)
	onlineMaxMoney        = decimal.RequireFromString("9999999999.99")
)

type OnlineCustomer struct {
	Title    string `json:"title"`
	Detail   string `json:"detail"`
	Note     string `json:"note,omitempty"`
	FullName string `json:"fullName,omitempty"`
	Phone    string `json:"phone,omitempty"`
	Email    string `json:"email,omitempty"`
}
type OnlineItemRequest struct {
	ProductID uint            `json:"product_id"`
	Quantity  decimal.Decimal `json:"quantity"`
}
type OnlineOrderRequest struct {
	Service        string              `json:"-"`
	Principal      string              `json:"principal"`
	Source         string              `json:"source"`
	IdempotencyKey string              `json:"-"`
	LegacyOrderID  string              `json:"legacy_order_id"`
	UserID         string              `json:"user_id,omitempty"`
	Customer       OnlineCustomer      `json:"customer"`
	PaymentMethod  string              `json:"payment_method"`
	Items          []OnlineItemRequest `json:"items"`
	ExpectedTotal  *decimal.Decimal    `json:"expected_total,omitempty"`
}
type OnlineOrderItem struct {
	ProductID   string `json:"product_id"`
	Barcode     string `json:"barcode"`
	ProductName string `json:"product_name"`
	Quantity    string `json:"quantity"`
	UnitPrice   string `json:"unit_price"`
	LineTotal   string `json:"line_total"`
}
type OnlineOrderSnapshot struct {
	ID            string            `json:"id"`
	LegacyOrderID string            `json:"legacy_order_id"`
	UserID        string            `json:"user_id,omitempty"`
	Source        string            `json:"source"`
	Customer      OnlineCustomer    `json:"customer" gorm:"-"`
	PaymentMethod string            `json:"payment_method"`
	PaymentStatus string            `json:"payment_status"`
	Status        string            `json:"status"`
	TotalAmount   string            `json:"total_amount"`
	SaleID        *uint             `json:"sale_id,omitempty"`
	Version       int64             `json:"version"`
	CreatedAt     time.Time         `json:"created_at"`
	UpdatedAt     time.Time         `json:"updated_at"`
	Items         []OnlineOrderItem `json:"items" gorm:"-"`
}
type OnlineOrderService struct{ DB *gorm.DB }

func NewOnlineOrderService(db *gorm.DB) *OnlineOrderService {
	// SQL error logging must not interpolate private customer/outbox JSON.
	return &OnlineOrderService{DB: db.Session(&gorm.Session{Logger: logger.Default.LogMode(logger.Silent)})}
}

func normalizeOnlineRequest(req OnlineOrderRequest) (OnlineOrderRequest, string, error) {
	req.Source = strings.ToUpper(strings.TrimSpace(req.Source))
	req.Customer.Title = strings.TrimSpace(req.Customer.Title)
	req.Customer.Detail = strings.TrimSpace(req.Customer.Detail)
	if req.Service == "" || len(req.Service) > 64 || req.Principal == "" || len(req.Principal) > 128 || !onlineKeyPattern.MatchString(req.IdempotencyKey) || !legacyOrderPattern.MatchString(req.LegacyOrderID) || (req.UserID != "" && !legacyOrderPattern.MatchString(req.UserID)) || (req.Source != "WEB" && req.Source != "MOBILE") || (req.PaymentMethod != "cash" && req.PaymentMethod != "card") || req.Customer.Title == "" || req.Customer.Detail == "" || len(req.Customer.Title) > 200 || len(req.Customer.Detail) > 4000 || len(req.Customer.Note) > 2000 || len(req.Customer.FullName) > 200 || len(req.Customer.Phone) > 40 || len(req.Customer.Email) > 254 || len(req.Items) < 1 || len(req.Items) > 100 {
		return req, "", ErrOnlineInvalid
	}
	merged := map[uint]decimal.Decimal{}
	for _, item := range req.Items {
		if item.ProductID == 0 || !item.Quantity.GreaterThan(decimal.Zero) || !item.Quantity.Equal(item.Quantity.Truncate(2)) || item.Quantity.GreaterThan(onlineMaxMoney) {
			return req, "", ErrOnlineInvalid
		}
		merged[item.ProductID] = merged[item.ProductID].Add(item.Quantity)
		if merged[item.ProductID].GreaterThan(onlineMaxMoney) {
			return req, "", ErrOnlineInvalid
		}
	}
	req.Items = make([]OnlineItemRequest, 0, len(merged))
	for id, q := range merged {
		req.Items = append(req.Items, OnlineItemRequest{ProductID: id, Quantity: q})
	}
	sort.Slice(req.Items, func(i, j int) bool { return req.Items[i].ProductID < req.Items[j].ProductID })
	if req.ExpectedTotal != nil && (req.ExpectedTotal.IsNegative() || !req.ExpectedTotal.Equal(req.ExpectedTotal.Round(2)) || req.ExpectedTotal.GreaterThan(onlineMaxMoney)) {
		return req, "", ErrOnlineInvalid
	}
	// Request identity excludes generated IDs and display/expected prices. A retry
	// returns the original authoritative order even after catalog prices change.
	canonical := struct {
		UserID, Source, PaymentMethod string
		Customer                      OnlineCustomer
		Items                         []OnlineItemRequest
	}{req.UserID, req.Source, req.PaymentMethod, req.Customer, req.Items}
	raw, err := json.Marshal(canonical)
	if err != nil {
		return req, "", ErrOnlineInvalid
	}
	sum := sha256.Sum256(raw)
	return req, hex.EncodeToString(sum[:]), nil
}

func AvailableProductStock(db *gorm.DB, productID uint) (decimal.Decimal, error) {
	return decimalFromQuery(db, `SELECT (
 COALESCE((SELECT SUM(CASE WHEN type IN ('in','correction') THEN quantity WHEN type IN ('out','waste') THEN -quantity ELSE 0 END) FROM stock_movements WHERE product_id=?),0)
 - COALESCE((SELECT SUM(quantity) FROM online_reservations WHERE product_id=? AND status='active'),0))::text`, productID, productID)
}

func (s *OnlineOrderService) Create(ctx context.Context, request OnlineOrderRequest) (OnlineOrderSnapshot, error) {
	req, hash, err := normalizeOnlineRequest(request)
	if err != nil {
		return OnlineOrderSnapshot{}, err
	}
	var result OnlineOrderSnapshot
	err = s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		customer, _ := json.Marshal(req.Customer)
		var id string
		inserted := tx.Raw(`INSERT INTO online_orders(legacy_order_id,service_scope,principal,source,idempotency_key,request_hash,user_id,customer,payment_method)
   VALUES(?,?,?,?,?,?,NULLIF(?,''),CAST(? AS jsonb),?)
   ON CONFLICT(service_scope,principal,source,idempotency_key) DO NOTHING RETURNING id::text`, req.LegacyOrderID, req.Service, req.Principal, req.Source, req.IdempotencyKey, hash, req.UserID, string(customer), req.PaymentMethod).Scan(&id)
		if inserted.Error != nil {
			return inserted.Error
		}
		if id == "" {
			var prior struct{ ID, RequestHash string }
			if err := tx.Raw(`SELECT id::text,request_hash FROM online_orders WHERE service_scope=? AND principal=? AND source=? AND idempotency_key=? FOR UPDATE`, req.Service, req.Principal, req.Source, req.IdempotencyKey).Scan(&prior).Error; err != nil {
				return err
			}
			if prior.ID == "" {
				return ErrOnlineNotFound
			}
			if prior.RequestHash != hash {
				return ErrOnlineIdempotency
			}
			var err error
			result, err = onlineSnapshot(tx, req.Service, prior.ID)
			return err
		}
		ids := make([]uint, 0, len(req.Items))
		for _, item := range req.Items {
			ids = append(ids, item.ProductID)
		}
		var products []models.Product
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id IN ?", ids).Order("id ASC").Find(&products).Error; err != nil {
			return err
		}
		if len(products) != len(ids) {
			return ErrOnlineInvalid
		}
		byID := map[uint]models.Product{}
		for _, p := range products {
			byID[p.ID] = p
		}
		var now time.Time
		if err := tx.Raw("SELECT CURRENT_TIMESTAMP").Scan(&now).Error; err != nil {
			return err
		}
		total := decimal.Zero
		for _, item := range req.Items {
			p := byID[item.ProductID]
			if !p.IsActive || !p.IsOnlineActive || !p.SalePrice.GreaterThan(decimal.Zero) || strings.TrimSpace(p.Name) == "" || utf8.RuneCountInString(p.Name) > 255 || (p.Barcode != nil && utf8.RuneCountInString(*p.Barcode) > 100) {
				return ErrOnlineInvalid
			}
			price := p.SalePrice
			if p.IsCampaign && p.CampaignPrice != nil && p.CampaignPrice.GreaterThan(decimal.Zero) && p.CampaignPrice.LessThan(p.SalePrice) && (p.CampaignStartAt == nil || !now.Before(*p.CampaignStartAt)) && (p.CampaignEndAt == nil || now.Before(*p.CampaignEndAt)) {
				price = *p.CampaignPrice
			}
			stock, err := AvailableProductStock(tx, p.ID)
			if err != nil {
				return err
			}
			if stock.LessThan(item.Quantity) {
				return ErrOnlineStock
			}
			line := price.Mul(item.Quantity).Round(2)
			if !line.GreaterThan(decimal.Zero) || total.Add(line).GreaterThan(onlineMaxMoney) {
				return ErrOnlineInvalid
			}
			total = total.Add(line)
			barcode := ""
			if p.Barcode != nil {
				barcode = *p.Barcode
			}
			if err = tx.Exec(`INSERT INTO online_order_items(order_id,product_id,barcode,product_name,quantity,unit_price,line_total) VALUES(?,?,?,?,?,?,?)`, id, p.ID, barcode, p.Name, item.Quantity, price, line).Error; err != nil {
				return err
			}
			if err = tx.Exec(`INSERT INTO online_reservations(order_id,product_id,quantity) VALUES(?,?,?)`, id, p.ID, item.Quantity).Error; err != nil {
				return err
			}
		}
		if req.ExpectedTotal != nil && !total.Equal(*req.ExpectedTotal) {
			return ErrOnlinePriceChanged
		}
		if err := tx.Exec("UPDATE online_orders SET total_amount=? WHERE id=?", total, id).Error; err != nil {
			return err
		}
		var err error
		result, err = emitOnlineSnapshot(tx, req.Service, id)
		return err
	})
	return result, err
}
