-- Roll back application versions/flags while preserving orders and reservations.
-- Do not remove stock guards or drop tables while reservations/outbox events exist.
-- Stop new checkout, reconcile pending orders/outbox and retain the schema.
SELECT 1;
