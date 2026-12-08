ALTER TABLE sales ADD COLUMN IF NOT EXISTS source VARCHAR(8) NOT NULL DEFAULT 'POS';

CREATE TABLE IF NOT EXISTS online_orders (
 id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
 legacy_order_id VARCHAR(24) NOT NULL UNIQUE CHECK (legacy_order_id ~ '^[0-9a-f]{24}$'),
 service_scope TEXT NOT NULL,
 principal TEXT NOT NULL,
 source VARCHAR(8) NOT NULL CHECK (source IN ('WEB','MOBILE')),
 idempotency_key VARCHAR(128) NOT NULL,
 request_hash VARCHAR(64) NOT NULL,
 user_id VARCHAR(24),
 customer JSONB NOT NULL,
 payment_method VARCHAR(20) NOT NULL CHECK (payment_method IN ('cash','card')),
 payment_status VARCHAR(12) NOT NULL DEFAULT 'unpaid' CHECK (payment_status IN ('unpaid','paid')),
 status VARCHAR(24) NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','confirmed','preparing','ready','out_for_delivery','delivered','cancelled')),
 total_amount NUMERIC(12,2) NOT NULL DEFAULT 0 CHECK (total_amount >= 0),
 sale_id BIGINT UNIQUE REFERENCES sales(id),
 version BIGINT NOT NULL DEFAULT 1,
 created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
 updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
 UNIQUE(service_scope,principal,source,idempotency_key)
);
CREATE INDEX IF NOT EXISTS idx_online_orders_user ON online_orders(user_id,created_at DESC);
CREATE INDEX IF NOT EXISTS idx_online_orders_status ON online_orders(status,created_at);

CREATE TABLE IF NOT EXISTS online_order_items (
 order_id UUID NOT NULL REFERENCES online_orders(id),
 product_id BIGINT NOT NULL REFERENCES products(id),
 barcode TEXT NOT NULL,
 product_name TEXT NOT NULL,
 quantity NUMERIC(12,2) NOT NULL CHECK (quantity > 0),
 unit_price NUMERIC(12,2) NOT NULL CHECK (unit_price > 0),
 line_total NUMERIC(12,2) NOT NULL CHECK (line_total > 0),
 PRIMARY KEY(order_id,product_id)
);
CREATE TABLE IF NOT EXISTS online_reservations (
 order_id UUID NOT NULL REFERENCES online_orders(id),
 product_id BIGINT NOT NULL REFERENCES products(id),
 quantity NUMERIC(12,2) NOT NULL CHECK (quantity > 0),
 status VARCHAR(12) NOT NULL DEFAULT 'active' CHECK (status IN ('active','released','consumed')),
 created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
 updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
 PRIMARY KEY(order_id,product_id)
);
CREATE INDEX IF NOT EXISTS idx_online_reservations_active_product ON online_reservations(product_id) INCLUDE(quantity) WHERE status='active';

CREATE TABLE IF NOT EXISTS online_outbox (
 id BIGSERIAL PRIMARY KEY,
 order_id UUID NOT NULL REFERENCES online_orders(id),
 version BIGINT NOT NULL,
 payload JSONB NOT NULL,
 created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
 delivered_at TIMESTAMPTZ,
 UNIQUE(order_id,version)
);
CREATE INDEX IF NOT EXISTS idx_online_outbox_pending ON online_outbox(id) WHERE delivered_at IS NULL;

-- Every writer, including old POS/CSV/warehouse code, shares the product lock.
-- VOLATILE PL/pgSQL queries refresh their READ COMMITTED snapshots after a wait.
CREATE OR REPLACE FUNCTION central_guard_stock_movement() RETURNS TRIGGER
LANGUAGE plpgsql VOLATILE SET search_path FROM CURRENT AS $$
DECLARE old_id BIGINT; new_id BIGINT; pid BIGINT; physical NUMERIC; reserved NUMERIC; delta NUMERIC;
BEGIN
 IF TG_OP <> 'INSERT' THEN old_id := OLD.product_id; END IF;
 IF TG_OP <> 'DELETE' THEN
  new_id := NEW.product_id;
  IF NEW.quantity <= 0 OR NEW.quantity::text IN ('NaN','Infinity','-Infinity') THEN
   RAISE EXCEPTION 'invalid stock quantity' USING ERRCODE='23514';
  END IF;
 END IF;
 PERFORM id FROM products WHERE id IN (old_id,new_id) ORDER BY id FOR UPDATE;
 FOR pid IN SELECT id FROM products WHERE id IN (old_id,new_id) ORDER BY id LOOP
  SELECT COALESCE(SUM(CASE WHEN type IN ('in','correction') THEN quantity WHEN type IN ('out','waste') THEN -quantity ELSE 0 END),0)
  INTO physical FROM stock_movements WHERE product_id=pid;
  SELECT COALESCE(SUM(quantity),0) INTO reserved FROM online_reservations WHERE product_id=pid AND status='active';
  delta := 0;
  IF TG_OP <> 'DELETE' AND new_id=pid THEN
   delta := delta + CASE WHEN NEW.type IN ('in','correction') THEN NEW.quantity WHEN NEW.type IN ('out','waste') THEN -NEW.quantity ELSE 0 END;
  END IF;
  IF TG_OP <> 'INSERT' AND old_id=pid THEN
   delta := delta - CASE WHEN OLD.type IN ('in','correction') THEN OLD.quantity WHEN OLD.type IN ('out','waste') THEN -OLD.quantity ELSE 0 END;
  END IF;
  IF physical::text IN ('NaN','Infinity','-Infinity') OR reserved::text IN ('NaN','Infinity','-Infinity') OR physical+delta-reserved < 0 THEN
   RAISE EXCEPTION 'insufficient available stock' USING ERRCODE='23514';
  END IF;
 END LOOP;
 IF TG_OP='DELETE' THEN RETURN OLD; END IF;
 RETURN NEW;
END $$;
DROP TRIGGER IF EXISTS central_guard_stock_movement ON stock_movements;
CREATE TRIGGER central_guard_stock_movement BEFORE INSERT OR UPDATE OR DELETE ON stock_movements
FOR EACH ROW EXECUTE FUNCTION central_guard_stock_movement();

CREATE OR REPLACE FUNCTION central_guard_reservation() RETURNS TRIGGER
LANGUAGE plpgsql VOLATILE SET search_path FROM CURRENT AS $$
DECLARE old_id BIGINT; new_id BIGINT; pid BIGINT; physical NUMERIC; reserved NUMERIC; delta NUMERIC;
BEGIN
 IF TG_OP <> 'INSERT' THEN old_id := OLD.product_id; END IF;
 IF TG_OP <> 'DELETE' THEN
  new_id := NEW.product_id;
  IF NEW.quantity <= 0 OR NEW.quantity::text IN ('NaN','Infinity','-Infinity') THEN
   RAISE EXCEPTION 'invalid reservation quantity' USING ERRCODE='23514';
  END IF;
 END IF;
 PERFORM id FROM products WHERE id IN (old_id,new_id) ORDER BY id FOR UPDATE;
 FOR pid IN SELECT id FROM products WHERE id IN (old_id,new_id) ORDER BY id LOOP
  SELECT COALESCE(SUM(CASE WHEN type IN ('in','correction') THEN quantity WHEN type IN ('out','waste') THEN -quantity ELSE 0 END),0)
  INTO physical FROM stock_movements WHERE product_id=pid;
  SELECT COALESCE(SUM(quantity),0) INTO reserved FROM online_reservations WHERE product_id=pid AND status='active';
  delta := 0;
  IF TG_OP <> 'DELETE' AND new_id=pid AND NEW.status='active' THEN delta:=delta+NEW.quantity; END IF;
  IF TG_OP <> 'INSERT' AND old_id=pid AND OLD.status='active' THEN delta:=delta-OLD.quantity; END IF;
  IF physical::text IN ('NaN','Infinity','-Infinity') OR reserved::text IN ('NaN','Infinity','-Infinity') OR physical-reserved-delta < 0 THEN
   RAISE EXCEPTION 'insufficient available stock' USING ERRCODE='23514';
  END IF;
 END LOOP;
 IF TG_OP='DELETE' THEN RETURN OLD; END IF;
 RETURN NEW;
END $$;
DROP TRIGGER IF EXISTS central_guard_reservation ON online_reservations;
CREATE TRIGGER central_guard_reservation BEFORE INSERT OR UPDATE OR DELETE ON online_reservations
FOR EACH ROW EXECUTE FUNCTION central_guard_reservation();
