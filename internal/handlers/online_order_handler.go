package handlers

import (
	"errors"
	"net/http"
	"regexp"
	"strconv"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"market-erp-backend/internal/services"
)

type OnlineOrderHandler struct{ Service *services.OnlineOrderService }

func NewOnlineOrderHandler(db *gorm.DB) *OnlineOrderHandler {
	return &OnlineOrderHandler{Service: services.NewOnlineOrderService(db)}
}

var onlineUUID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

func integrationScope(c *gin.Context) (string, bool) {
	service, ok := c.Get("service_scope")
	scope, typed := service.(string)
	if !ok || !typed || scope != "herevemarket" {
		c.AbortWithStatusJSON(401, gin.H{"error": "service authorization required"})
		return "", false
	}
	return scope, true
}
func integrationOrderID(c *gin.Context) (string, bool) {
	id := c.Param("id")
	if !onlineUUID.MatchString(id) {
		c.AbortWithStatusJSON(400, gin.H{"error": "invalid order id"})
		return "", false
	}
	return id, true
}
func onlineError(c *gin.Context, err error) {
	status, code, message := 503, "ERP_UNAVAILABLE", "central order unavailable"
	switch {
	case errors.Is(err, services.ErrOnlineStock):
		status, code, message = 409, "INSUFFICIENT_STOCK", "Stok yetersiz."
	case errors.Is(err, services.ErrOnlineIdempotency):
		status, code, message = 409, "IDEMPOTENCY_CONFLICT", "Sipariş anahtarı farklı bir istek için kullanıldı."
	case errors.Is(err, services.ErrOnlinePriceChanged):
		status, code, message = 409, "PRICE_CHANGED", "Güncel ürün fiyatları değişti."
	case errors.Is(err, services.ErrOnlineInvalid):
		status, code, message = 400, "INVALID_ORDER", "Sipariş veya ürünler doğrulanamadı."
	case errors.Is(err, services.ErrOnlineNotFound):
		status, code, message = 404, "ORDER_NOT_FOUND", "Sipariş bulunamadı."
	case errors.Is(err, services.ErrOnlineTransition):
		status, code, message = 409, "INVALID_TRANSITION", "Sipariş durumu bu işleme uygun değil."
	}
	c.AbortWithStatusJSON(status, gin.H{"error": message, "code": code})
}
func (h *OnlineOrderHandler) Create(c *gin.Context) {
	service, ok := integrationScope(c)
	if !ok {
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 1<<20)
	var req services.OnlineOrderRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		onlineError(c, services.ErrOnlineInvalid)
		return
	}
	req.Service = service
	req.IdempotencyKey = c.GetHeader("Idempotency-Key")
	order, err := h.Service.Create(c.Request.Context(), req)
	if err != nil {
		onlineError(c, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(201, order)
}
func (h *OnlineOrderHandler) Get(c *gin.Context) {
	service, ok := integrationScope(c)
	if !ok {
		return
	}
	id, ok := integrationOrderID(c)
	if !ok {
		return
	}
	order, err := h.Service.Get(c.Request.Context(), service, id)
	if err != nil {
		onlineError(c, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(200, order)
}
func (h *OnlineOrderHandler) Status(c *gin.Context) {
	service, ok := integrationScope(c)
	if !ok {
		return
	}
	id, ok := integrationOrderID(c)
	if !ok {
		return
	}
	var req struct {
		Status string `json:"status"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		onlineError(c, services.ErrOnlineInvalid)
		return
	}
	order, err := h.Service.SetStatus(c.Request.Context(), service, id, req.Status)
	if err != nil {
		onlineError(c, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(200, order)
}
func (h *OnlineOrderHandler) Collect(c *gin.Context) {
	service, ok := integrationScope(c)
	if !ok {
		return
	}
	id, ok := integrationOrderID(c)
	if !ok {
		return
	}
	order, err := h.Service.Collect(c.Request.Context(), service, id)
	if err != nil {
		onlineError(c, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(200, order)
}
func (h *OnlineOrderHandler) Outbox(c *gin.Context) {
	service, ok := integrationScope(c)
	if !ok {
		return
	}
	limit, err := strconv.Atoi(c.DefaultQuery("limit", "50"))
	if err != nil || limit < 1 || limit > 100 {
		c.JSON(400, gin.H{"error": "invalid limit"})
		return
	}
	events, err := h.Service.PendingOutbox(c.Request.Context(), service, limit)
	if err != nil {
		onlineError(c, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(200, gin.H{"data": events})
}
func (h *OnlineOrderHandler) Ack(c *gin.Context) {
	service, ok := integrationScope(c)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id < 1 {
		c.JSON(400, gin.H{"error": "invalid event id"})
		return
	}
	if err = h.Service.AckOutbox(c.Request.Context(), service, id); err != nil {
		onlineError(c, err)
		return
	}
	c.Status(204)
}
