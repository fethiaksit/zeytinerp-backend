-- Additive and restart-safe: existing products remain eligible by default.
-- Visibility still requires is_active and a valid positive sale_price.
ALTER TABLE products ADD COLUMN IF NOT EXISTS is_online_active BOOLEAN NOT NULL DEFAULT TRUE;
ALTER TABLE products ADD COLUMN IF NOT EXISTS is_campaign BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE products ADD COLUMN IF NOT EXISTS campaign_price NUMERIC(12,2);
ALTER TABLE products ADD COLUMN IF NOT EXISTS campaign_start_at TIMESTAMPTZ;
ALTER TABLE products ADD COLUMN IF NOT EXISTS campaign_end_at TIMESTAMPTZ;
ALTER TABLE products ADD COLUMN IF NOT EXISTS online_description TEXT NOT NULL DEFAULT '';
ALTER TABLE products ADD COLUMN IF NOT EXISTS online_sort_order INTEGER NOT NULL DEFAULT 0;
DO $$ BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid='products'::regclass AND conname='products_online_campaign_price_positive') THEN
        ALTER TABLE products ADD CONSTRAINT products_online_campaign_price_positive CHECK (campaign_price IS NULL OR campaign_price > 0);
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid='products'::regclass AND conname='products_online_campaign_dates') THEN
        ALTER TABLE products ADD CONSTRAINT products_online_campaign_dates CHECK (campaign_start_at IS NULL OR campaign_end_at IS NULL OR campaign_start_at < campaign_end_at);
    END IF;
END $$;
CREATE INDEX IF NOT EXISTS idx_products_online_catalog ON products (online_sort_order,name,id) WHERE is_active AND is_online_active AND sale_price > 0;
CREATE INDEX IF NOT EXISTS idx_products_online_category ON products (category,id) WHERE is_active AND is_online_active;
CREATE INDEX IF NOT EXISTS idx_products_online_brand ON products (brand,id) WHERE is_active AND is_online_active;
-- barcode already has a unique TEXT index; no numeric cast or barcode rewrite.
