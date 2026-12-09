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
