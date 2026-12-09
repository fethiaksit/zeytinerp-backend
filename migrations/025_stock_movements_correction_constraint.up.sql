DO $$
DECLARE
    r RECORD;
BEGIN
    FOR r IN
        SELECT conname
        FROM pg_constraint
        WHERE conrelid = 'stock_movements'::regclass
          AND contype = 'c'
          AND pg_get_constraintdef(oid) LIKE '%quantity%'
    LOOP
        EXECUTE format('ALTER TABLE stock_movements DROP CONSTRAINT %I', r.conname);
    END LOOP;
END $$;

ALTER TABLE stock_movements
    ADD CONSTRAINT stock_movements_quantity_check
    CHECK (
        (type = 'correction' AND quantity <> 0)
        OR (type IN ('in', 'out', 'waste') AND quantity > 0)
    );

CREATE OR REPLACE FUNCTION central_guard_stock_movement() RETURNS trigger AS $$
DECLARE old_id BIGINT; new_id BIGINT; pid BIGINT; physical NUMERIC; reserved NUMERIC; delta NUMERIC;
BEGIN
 IF TG_OP <> 'INSERT' THEN old_id := OLD.product_id; END IF;
 IF TG_OP <> 'DELETE' THEN
  new_id := NEW.product_id;
  IF NEW.quantity::text IN ('NaN','Infinity','-Infinity')
     OR (NEW.type = 'correction' AND NEW.quantity = 0)
     OR (NEW.type <> 'correction' AND NEW.quantity <= 0) THEN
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
END;
$$ LANGUAGE plpgsql;
