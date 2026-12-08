package services

import (
	"context"
	"encoding/json"
	"sort"

	"gorm.io/gorm"
)

func onlineSnapshot(tx *gorm.DB, service, id string) (OnlineOrderSnapshot, error) {
	var row struct{ Customer []byte }

	// Scan timestamps directly into the public snapshot to preserve their types.
	var snapshot OnlineOrderSnapshot
	query := tx.Raw(`SELECT id::text,legacy_order_id,COALESCE(user_id,'') AS user_id,source,payment_method,payment_status,status,total_amount::text,sale_id,version,created_at,updated_at
 FROM online_orders WHERE service_scope=? AND id=CAST(? AS uuid)`, service, id).Scan(&snapshot)
	if query.Error != nil {
		return snapshot, query.Error
	}
	if snapshot.ID == "" {
		return snapshot, ErrOnlineNotFound
	}
	if err := tx.Raw("SELECT customer FROM online_orders WHERE id=CAST(? AS uuid)", id).Scan(&row).Error; err != nil {
		return snapshot, err
	}
	if err := json.Unmarshal(row.Customer, &snapshot.Customer); err != nil {
		return snapshot, err
	}
	snapshot.Items = []OnlineOrderItem{}
	if err := tx.Raw(`SELECT product_id::text,barcode,product_name,quantity::text,unit_price::text,line_total::text FROM online_order_items WHERE order_id=CAST(? AS uuid) ORDER BY product_id`, id).Scan(&snapshot.Items).Error; err != nil {
		return snapshot, err
	}
	return snapshot, nil
}
func emitOnlineSnapshot(tx *gorm.DB, service, id string) (OnlineOrderSnapshot, error) {
	snapshot, err := onlineSnapshot(tx, service, id)
	if err != nil {
		return snapshot, err
	}
	payload, err := json.Marshal(snapshot)
	if err != nil {
		return snapshot, err
	}
	err = tx.Exec("INSERT INTO online_outbox(order_id,version,payload) VALUES(CAST(? AS uuid),?,CAST(? AS jsonb)) ON CONFLICT(order_id,version) DO NOTHING", id, snapshot.Version, string(payload)).Error
	return snapshot, err
}
func (s *OnlineOrderService) Get(ctx context.Context, service, id string) (OnlineOrderSnapshot, error) {
	return onlineSnapshot(s.DB.WithContext(ctx), service, id)
}

func lockOnlineOrder(tx *gorm.DB, service, id string) (OnlineOrderSnapshot, error) {
	var found string
	if err := tx.Raw("SELECT id::text FROM online_orders WHERE service_scope=? AND id=CAST(? AS uuid) FOR UPDATE", service, id).Scan(&found).Error; err != nil {
		return OnlineOrderSnapshot{}, err
	}
	if found == "" {
		return OnlineOrderSnapshot{}, ErrOnlineNotFound
	}
	return onlineSnapshot(tx, service, id)
}
func lockOnlineProducts(tx *gorm.DB, items []OnlineOrderItem) error {
	ids := make([]string, 0, len(items))
	for _, item := range items {
		ids = append(ids, item.ProductID)
	}
	sort.Strings(ids)
	// PostgreSQL sorts numerically before taking locks, including multi-item orders.
	var locked []uint
	return tx.Raw("SELECT id FROM products WHERE id IN ? ORDER BY id FOR UPDATE", ids).Scan(&locked).Error
}
func (s *OnlineOrderService) SetStatus(ctx context.Context, service, id, status string) (OnlineOrderSnapshot, error) {
	aliases := map[string]string{"approved": "confirmed", "processing": "preparing", "shipped": "out_for_delivery"}
	if v, ok := aliases[status]; ok {
		status = v
	}
	ranks := map[string]int{"pending": 0, "confirmed": 1, "preparing": 2, "ready": 3, "out_for_delivery": 4, "delivered": 5}
	if _, ok := ranks[status]; !ok && status != "cancelled" {
		return OnlineOrderSnapshot{}, ErrOnlineTransition
	}
	var result OnlineOrderSnapshot
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		order, err := lockOnlineOrder(tx, service, id)
		if err != nil {
			return err
		}
		if order.Status == status {
			result = order
			return nil
		}
		// Delivered/collected returns require a separate audited refund workflow.
		// A status edit must never silently undo a physical delivery or cash receipt.
		if order.Status == "cancelled" || order.Status == "delivered" || (status != "cancelled" && ranks[status] < ranks[order.Status]) {
			return ErrOnlineTransition
		}
		if err = lockOnlineProducts(tx, order.Items); err != nil {
			return err
		}
		if status == "cancelled" {
			if err = tx.Exec("UPDATE online_reservations SET status='released',updated_at=NOW() WHERE order_id=CAST(? AS uuid) AND status='active'", id).Error; err != nil {
				return err
			}
		} else if status == "delivered" {
			var active int64
			if err = tx.Table("online_reservations").Where("order_id=CAST(? AS uuid) AND status='active'", id).Count(&active).Error; err != nil {
				return err
			}
			if active != int64(len(order.Items)) {
				return ErrOnlineTransition
			}
			if err = tx.Exec("UPDATE online_reservations SET status='consumed',updated_at=NOW() WHERE order_id=CAST(? AS uuid) AND status='active'", id).Error; err != nil {
				return err
			}
			for _, item := range order.Items {
				if err = tx.Exec(`INSERT INTO stock_movements(product_id,movement_date,type,quantity,unit_price,note) VALUES(?,CURRENT_DATE,'out',?,?,?)`, item.ProductID, item.Quantity, item.UnitPrice, "Online delivery: "+id).Error; err != nil {
					return err
				}
			}
		}
		if err = tx.Exec("UPDATE online_orders SET status=?,version=version+1,updated_at=NOW() WHERE id=CAST(? AS uuid)", status, id).Error; err != nil {
			return err
		}
		result, err = emitOnlineSnapshot(tx, service, id)
		return err
	})
	return result, err
}

func (s *OnlineOrderService) Collect(ctx context.Context, service, id string) (OnlineOrderSnapshot, error) {
	var result OnlineOrderSnapshot
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		order, err := lockOnlineOrder(tx, service, id)
		if err != nil {
			return err
		}
		if order.PaymentStatus == "paid" {
			result = order
			return nil
		}
		if order.Status != "delivered" || order.SaleID != nil {
			return ErrOnlineTransition
		}
		var saleID uint
		if err = tx.Raw(`INSERT INTO sales(sale_no,payment_method,total_amount,created_by,source) VALUES(?,?,?,NULL,?) RETURNING id`, "ONLINE-"+id, order.PaymentMethod, order.TotalAmount, order.Source).Scan(&saleID).Error; err != nil {
			return err
		}
		for _, item := range order.Items {
			if err = tx.Exec(`INSERT INTO sale_items(sale_id,product_id,barcode,product_name,quantity,unit_price,line_total) VALUES(?,?,?,?,?,?,?)`, saleID, item.ProductID, item.Barcode, item.ProductName, item.Quantity, item.UnitPrice, item.LineTotal).Error; err != nil {
				return err
			}
		}
		if err = tx.Exec("UPDATE online_orders SET payment_status='paid',sale_id=?,version=version+1,updated_at=NOW() WHERE id=CAST(? AS uuid)", saleID, id).Error; err != nil {
			return err
		}
		result, err = emitOnlineSnapshot(tx, service, id)
		return err
	})
	return result, err
}

type OnlineOutboxEvent struct {
	ID      int64           `json:"id"`
	OrderID string          `json:"order_id"`
	Version int64           `json:"version"`
	Payload json.RawMessage `json:"payload"`
}

func (s *OnlineOrderService) PendingOutbox(ctx context.Context, service string, limit int) ([]OnlineOutboxEvent, error) {
	if limit < 1 || limit > 100 {
		limit = 50
	}
	rows := []OnlineOutboxEvent{}
	err := s.DB.WithContext(ctx).Raw(`SELECT e.id,e.order_id::text,e.version,e.payload FROM online_outbox e JOIN online_orders o ON o.id=e.order_id WHERE o.service_scope=? AND e.delivered_at IS NULL ORDER BY e.id LIMIT ?`, service, limit).Scan(&rows).Error
	return rows, err
}
func (s *OnlineOrderService) AckOutbox(ctx context.Context, service string, id int64) error {
	return s.DB.WithContext(ctx).Exec(`UPDATE online_outbox SET delivered_at=COALESCE(delivered_at,NOW()) WHERE id=? AND order_id IN (SELECT id FROM online_orders WHERE service_scope=?)`, id, service).Error
}
