ALTER TABLE account_daily_stats
    ADD COLUMN IF NOT EXISTS response_count INT NOT NULL DEFAULT 0
        CONSTRAINT chk_account_daily_stats_response_count CHECK (response_count >= 0);

-- Each burst includes its first reply, but never the next incoming message,
-- even when both have the same timestamp. The lookback is in local dates.
WITH ordered AS (
    SELECT c.account_id, m.chat_id, m.direction, m.sent_at,
           (m.sent_at AT TIME ZONE tz.name)::date AS day,
           LAG(CASE WHEN m.direction = 'in' THEN (m.sent_at AT TIME ZONE tz.name)::date END)
               OVER chronology AS previous_in_day,
           COUNT(*) FILTER (WHERE m.direction = 'out') OVER (
               chronology ROWS BETWEEN UNBOUNDED PRECEDING AND 1 PRECEDING
           ) AS out_before
    FROM messages m
    JOIN chats c ON c.id = m.chat_id
    JOIN accounts a ON a.id = c.account_id
    JOIN companies comp ON comp.id = a.company_id
    JOIN pg_timezone_names tz ON tz.name = comp.timezone
    WINDOW chronology AS (PARTITION BY m.chat_id ORDER BY m.sent_at, m.telegram_message_id)
), responses AS (
    SELECT account_id, day, direction,
           CASE WHEN direction = 'out' AND previous_in_day >= day - 30 THEN
               sent_at - MIN(sent_at) FILTER (WHERE direction = 'in') OVER (
                   PARTITION BY chat_id, out_before ORDER BY day
                   RANGE BETWEEN INTERVAL '30 days' PRECEDING AND CURRENT ROW
               )
           END AS duration
    FROM ordered
), measured AS (
    SELECT account_id, day,
           COUNT(*) FILTER (WHERE direction = 'in') AS messages_in,
           COUNT(*) FILTER (WHERE direction = 'out') AS messages_out,
           COUNT(duration) AS response_count,
           COALESCE(AVG(EXTRACT(EPOCH FROM duration) * 1000000000), 0)::bigint AS avg_response_time
    FROM responses
    GROUP BY account_id, day
)
UPDATE account_daily_stats s
SET response_count = m.response_count,
    -- Only replace derived averages when the day's counters match the transcript.
    -- Rolling back drops the new count but retains corrected historical averages.
    avg_response_time = CASE WHEN s.messages_in = m.messages_in AND s.messages_out = m.messages_out
                             THEN m.avg_response_time ELSE s.avg_response_time END
FROM measured m
WHERE s.account_id = m.account_id AND s.day = m.day AND s.response_count = 0;

-- For legacy aggregates without recoverable history or a valid time zone,
-- a positive mean establishes that at least one response was measured.
UPDATE account_daily_stats
SET response_count = 1
WHERE response_count = 0 AND avg_response_time > 0;
