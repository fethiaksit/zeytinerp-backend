CREATE TABLE IF NOT EXISTS order_reminders (
 id BIGSERIAL PRIMARY KEY,
 name VARCHAR(200) NOT NULL,
 weekday INTEGER NOT NULL CHECK (weekday BETWEEN 0 AND 6),
 hour INTEGER NOT NULL CHECK (hour BETWEEN 0 AND 23),
 minute INTEGER NOT NULL CHECK (minute BETWEEN 0 AND 59),
 repeat_minutes INTEGER NOT NULL CHECK (repeat_minutes BETWEEN 1 AND 1440),
 scheduled_at TIMESTAMPTZ NOT NULL,
 next_at TIMESTAMPTZ NOT NULL,
 enabled BOOLEAN NOT NULL DEFAULT TRUE,
 seed_key TEXT UNIQUE
);
CREATE TABLE IF NOT EXISTS order_reminder_events (
 id BIGSERIAL PRIMARY KEY,
 reminder_id BIGINT NOT NULL REFERENCES order_reminders(id),
 action TEXT NOT NULL CHECK (action IN ('approve','reject','snooze')),
 created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
INSERT INTO order_reminders (name, weekday, hour, minute, repeat_minutes, scheduled_at, next_at, seed_key)
SELECT 'Marlboro / Philip Morris', 1, 14, 0, 30, due, due, 'default-marlboro'
FROM (SELECT (date_trunc('week', NOW() AT TIME ZONE 'Europe/Istanbul') + interval '14 hours') AT TIME ZONE 'Europe/Istanbul' AS due) s
ON CONFLICT (seed_key) DO NOTHING;
