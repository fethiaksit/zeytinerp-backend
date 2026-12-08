-- Missing-products shopping list. This is not an inventory or purchasing transaction.
CREATE TABLE IF NOT EXISTS shortage_items (
    id BIGSERIAL PRIMARY KEY,
    product_id BIGINT NULL REFERENCES products(id) ON DELETE SET NULL,
    product_name TEXT NOT NULL,
    quantity BIGINT NOT NULL CHECK (quantity BETWEEN 1 AND 100000),
    note TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'ordered', 'received')),
    reported_by TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    received_at TIMESTAMPTZ NULL
);
CREATE INDEX IF NOT EXISTS idx_shortage_items_status_created ON shortage_items(status, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_shortage_items_product ON shortage_items(product_id);
