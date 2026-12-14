ALTER TABLE shortage_items ADD COLUMN IF NOT EXISTS received_quantity BIGINT NOT NULL DEFAULT 0;
UPDATE shortage_items SET received_quantity = quantity WHERE status = 'received' AND received_quantity = 0;
DO $$ BEGIN
IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'shortage_received_quantity_check' AND conrelid = 'shortage_items'::regclass) THEN
ALTER TABLE shortage_items ADD CONSTRAINT shortage_received_quantity_check CHECK (received_quantity >= 0 AND received_quantity <= quantity);
END IF;
END $$;
