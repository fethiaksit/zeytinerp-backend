-- Operational rollback: disable ERP_STORE_ENABLED and CENTRAL_ERP_ENABLED.
-- Keep additive columns and their data for backwards-compatible application rollback.
-- No DROP COLUMN or changes to physical prices, products, orders or stock movements.
SELECT 1;
