package handlers

import (
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

type StoreCatalogHandler struct{ DB *gorm.DB }

// Bound syntax before decimal parsing: exponent alignment can allocate enormous
// integers even when the eventual value would be rejected by a numeric limit.
var storePriceFilterPattern = regexp.MustCompile(`^[0-9]{1,10}(\.[0-9]{1,2})?$`)

func NewStoreCatalogHandler(db *gorm.DB) *StoreCatalogHandler { return &StoreCatalogHandler{DB: db} }

// This explicit DTO is the public allowlist. Never serialize models.Product here.
type StoreProduct struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	Barcode        string `json:"barcode"`
	Category       string `json:"category"`
	Brand          string `json:"brand"`
	Description    string `json:"description"`
	ImageURL       string `json:"image_url"`
	SalePrice      string `json:"sale_price"`
	Price          string `json:"price"`
	Stock          string `json:"stock"`
	InStock        bool   `json:"in_stock"`
	IsCampaign     bool   `json:"is_campaign"`
	IsActive       bool   `json:"is_active"`
	IsOnlineActive bool   `json:"is_online_active"`
}

type storeProductRow struct {
	ID                                                    uint
	Name, Barcode, Category, Brand, Description, ImageURL string
	SalePrice, Price, Stock                               decimal.Decimal
	IsCampaign                                            bool
}

const storeCampaignSQL = `(p.is_campaign AND p.campaign_price > 0 AND p.campaign_price < p.sale_price
 AND (p.campaign_start_at IS NULL OR p.campaign_start_at <= CURRENT_TIMESTAMP)
 AND (p.campaign_end_at IS NULL OR p.campaign_end_at > CURRENT_TIMESTAMP))`

const storeCatalogSQL = `SELECT p.id,p.name,COALESCE(p.barcode,'') AS barcode,p.category,p.brand,
 CASE WHEN p.online_description <> '' THEN p.online_description ELSE p.description END AS description,
 p.image_url,p.sale_price,p.online_sort_order,p.created_at,
 CASE WHEN ` + storeCampaignSQL + ` THEN p.campaign_price ELSE p.sale_price END AS price,
 COALESCE(` + storeCampaignSQL + `,false) AS is_campaign,
 COALESCE((SELECT SUM(CASE WHEN sm.type IN ('in','correction') THEN sm.quantity WHEN sm.type IN ('out','waste') THEN -sm.quantity ELSE 0 END)
 FROM stock_movements sm WHERE sm.product_id=p.id),0)
 - COALESCE((SELECT SUM(r.quantity) FROM online_reservations r WHERE r.product_id=p.id AND r.status='active'),0) AS stock
 FROM products p WHERE p.is_active AND p.is_online_active AND p.sale_price > 0
 AND p.sale_price::text NOT IN ('NaN','Infinity','-Infinity')
 AND BTRIM(p.name) <> '' AND CHAR_LENGTH(p.name) <= 255 AND CHAR_LENGTH(COALESCE(p.barcode,'')) <= 100`

func (h *StoreCatalogHandler) query(c *gin.Context) *gorm.DB {
	return h.DB.WithContext(c.Request.Context()).Table("(" + storeCatalogSQL + ") AS catalog")
}

func (r storeProductRow) dto() StoreProduct {
	return StoreProduct{ID: strconv.FormatUint(uint64(r.ID), 10), Name: r.Name, Barcode: r.Barcode, Category: r.Category, Brand: r.Brand,
		Description: r.Description, ImageURL: r.ImageURL, SalePrice: r.SalePrice.StringFixed(2), Price: r.Price.StringFixed(2), Stock: r.Stock.String(),
		InStock: r.Stock.GreaterThan(decimal.Zero), IsCampaign: r.IsCampaign, IsActive: true, IsOnlineActive: true}
}

func storePage(c *gin.Context) (int, int, bool) {
	page, e1 := strconv.Atoi(c.DefaultQuery("page", "1"))
	limit, e2 := strconv.Atoi(c.DefaultQuery("limit", "20"))
	if e1 != nil || e2 != nil || page < 1 || page > 1000000 || limit < 1 || limit > 100 {
		fail(c, 400, "invalid pagination")
		return 0, 0, false
	}
	return page, limit, true
}

func (h *StoreCatalogHandler) List(c *gin.Context)      { h.list(c, false) }
func (h *StoreCatalogHandler) Campaigns(c *gin.Context) { h.list(c, true) }
func (h *StoreCatalogHandler) list(c *gin.Context, campaigns bool) {
	if _, err := url.ParseQuery(c.Request.URL.RawQuery); err != nil {
		fail(c, 400, "invalid query encoding")
		return
	}
	page, limit, valid := storePage(c)
	if !valid {
		return
	}
	q := h.query(c)
	if raw, present := c.GetQuery("ids"); present {
		ids := strings.Split(raw, ",")
		if len(ids) > 100 {
			fail(c, 400, "too many product IDs")
			return
		}
		for _, id := range ids {
			value, err := strconv.ParseUint(id, 10, 64)
			if err != nil || value == 0 || strconv.FormatUint(value, 10) != id {
				fail(c, 400, "invalid product IDs")
				return
			}
		}
		q = q.Where("id IN ?", ids)
	}
	if campaigns {
		q = q.Where("is_campaign = true")
	}
	for _, field := range []string{"category", "brand", "barcode"} {
		if v := strings.TrimSpace(c.Query(field)); v != "" {
			if len(v) > 200 {
				fail(c, 400, "filter too long")
				return
			}
			q = q.Where(field+" = ?", v)
		}
	}
	if term := strings.TrimSpace(c.Query("search")); term != "" {
		if len(term) > 200 {
			fail(c, 400, "search too long")
			return
		}
		q = q.Where("(name ILIKE ? OR barcode ILIKE ?)", "%"+term+"%", "%"+term+"%")
	}
	var min, max *decimal.Decimal
	for _, filter := range []struct {
		key, alias, op string
		dest           **decimal.Decimal
	}{{"minPrice", "min_price", ">=", &min}, {"maxPrice", "max_price", "<=", &max}} {
		if raw := c.DefaultQuery(filter.key, c.Query(filter.alias)); raw != "" {
			if len(raw) > 13 || !storePriceFilterPattern.MatchString(raw) {
				fail(c, 400, "invalid price filter")
				return
			}
			v, err := decimal.NewFromString(raw)
			if err != nil || v.IsNegative() || v.GreaterThan(decimal.RequireFromString("9999999999.99")) {
				fail(c, 400, "invalid price filter")
				return
			}
			*filter.dest = &v
			q = q.Where("price "+filter.op+" ?", v)
		}
	}
	if min != nil && max != nil && min.GreaterThan(*max) {
		fail(c, 400, "invalid price range")
		return
	}
	for _, filter := range []struct{ key, alias, column string }{{"inStock", "in_stock", "stock > 0"}, {"isCampaign", "is_campaign", "is_campaign"}} {
		if raw := c.DefaultQuery(filter.key, c.Query(filter.alias)); raw != "" {
			if raw != "true" && raw != "false" {
				fail(c, 400, "invalid boolean filter")
				return
			}
			if raw == "true" {
				q = q.Where(filter.column)
			} else {
				q = q.Where("NOT (" + filter.column + ")")
			}
		}
	}
	sort := c.DefaultQuery("sort", "default")
	orders := map[string]string{"default": "online_sort_order ASC,name ASC,id ASC", "price_asc": "price ASC,id ASC", "price_desc": "price DESC,id ASC", "newest": "created_at DESC,id DESC"}
	order, ok := orders[sort]
	if !ok {
		fail(c, 400, "invalid sort")
		return
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		fail(c, 503, "catalog unavailable")
		return
	}
	rows := []storeProductRow{}
	if err := q.Order(order).Limit(limit).Offset((page - 1) * limit).Find(&rows).Error; err != nil {
		fail(c, 503, "catalog unavailable")
		return
	}
	products := make([]StoreProduct, 0, len(rows))
	for _, row := range rows {
		products = append(products, row.dto())
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, gin.H{"data": products, "pagination": gin.H{"page": page, "limit": limit, "total": total, "totalPages": (total + int64(limit) - 1) / int64(limit)}})
}

func (h *StoreCatalogHandler) one(c *gin.Context, byBarcode bool) (storeProductRow, bool) {
	q := h.query(c)
	if byBarcode {
		v := c.Param("barcode")
		if v == "" || len(v) > 200 {
			fail(c, 400, "invalid barcode")
			return storeProductRow{}, false
		}
		q = q.Where("barcode = ?", v)
	} else {
		id, ok := parseID(c)
		if !ok {
			return storeProductRow{}, false
		}
		q = q.Where("id = ?", id)
	}
	var row storeProductRow
	if err := q.Limit(1).Find(&row).Error; err != nil {
		fail(c, 503, "catalog unavailable")
		return row, false
	}
	if row.ID == 0 {
		fail(c, 404, "product not found")
		return row, false
	}
	c.Header("Cache-Control", "no-store")
	return row, true
}
func (h *StoreCatalogHandler) Get(c *gin.Context) {
	if row, ok := h.one(c, false); ok {
		c.JSON(200, row.dto())
	}
}
func (h *StoreCatalogHandler) ByBarcode(c *gin.Context) {
	if row, ok := h.one(c, true); ok {
		c.JSON(200, row.dto())
	}
}
func (h *StoreCatalogHandler) Stock(c *gin.Context) {
	if row, ok := h.one(c, false); ok {
		c.JSON(200, gin.H{"product_id": strconv.FormatUint(uint64(row.ID), 10), "stock": row.Stock.String(), "in_stock": row.Stock.GreaterThan(decimal.Zero)})
	}
}
func (h *StoreCatalogHandler) Categories(c *gin.Context) {
	rows := []struct{ Category string }{}
	if err := h.query(c).Select("DISTINCT category").Where("category <> ''").Order("category ASC").Scan(&rows).Error; err != nil {
		fail(c, 503, "catalog unavailable")
		return
	}
	result := make([]gin.H, 0, len(rows))
	for _, row := range rows {
		result = append(result, gin.H{"id": row.Category, "name": row.Category, "isActive": true})
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(200, result)
}
