package postgres

// Keep the cached and personal-chat paths aligned with migration 000024.
// The initial scan extends 30 days before the range. Each reply still needs
// its own local-date window, even when an import spans several months.
const responseDurationsCTE = `
	ordered_messages AS (
		SELECT account_id, chat_id, direction, sent_at, day,
		       LAG(CASE WHEN direction = 'in' THEN day END) OVER chronology AS previous_in_day,
		       COUNT(*) FILTER (WHERE direction = 'out') OVER (
		           chronology ROWS BETWEEN UNBOUNDED PRECEDING AND 1 PRECEDING
		       ) AS out_before
		FROM message_context
		WINDOW chronology AS (PARTITION BY chat_id ORDER BY sent_at, telegram_message_id)
	), responses AS (
		SELECT account_id, chat_id, day, direction, sent_at,
		       CASE WHEN direction = 'out' AND previous_in_day >= day - 30 THEN
		           sent_at - MIN(sent_at) FILTER (WHERE direction = 'in') OVER (
		               PARTITION BY chat_id, out_before ORDER BY day
		               RANGE BETWEEN INTERVAL '30 days' PRECEDING AND CURRENT ROW
		           )
		       END AS duration
		FROM ordered_messages
	)`

// Effective stats preserve existing imported aggregates when no personal chat
// is confirmed. Otherwise the working rows are rebuilt from the current
// classification in the same statement so a concurrent correction cannot mix
// cached and filtered data. Imported counters remain available when all
// confirmations are removed. Parameters are company ID, local date bounds, and
// an optional account ID.
//
// Historical imports do not record which chat created a contact counter. The
// reconstructed count uses the earliest working chat per company contact, by
// its first message or the recorded last-message time for an empty dialog.
const effectiveAccountDailyStatsCTE = `
	WITH work_context AS MATERIALIZED (
		SELECT comp.id, comp.timezone
		FROM companies comp
		WHERE comp.id = $1
		  AND EXISTS (SELECT 1 FROM confirmed_personal_chats p WHERE p.company_id = comp.id)
	), working_chats AS MATERIALIZED (
		SELECT c.id, c.account_id, c.contact_id, c.last_message_at, wc.timezone
		FROM work_context wc
		JOIN accounts a ON a.company_id = wc.id
		JOIN chats c ON c.account_id = a.id
		JOIN contacts ct ON ct.id = c.contact_id AND ct.company_id = wc.id
		WHERE NOT EXISTS (
			SELECT 1 FROM confirmed_personal_chats p WHERE p.chat_id = c.id AND p.company_id = wc.id
		)
	), message_context AS (
		SELECT wc.account_id, m.chat_id, m.telegram_message_id, m.direction, m.sent_at,
		       (m.sent_at AT TIME ZONE wc.timezone)::date AS day
		FROM working_chats wc
		JOIN messages m ON m.chat_id = wc.id
		WHERE ($4::bigint IS NULL OR wc.account_id = $4)
		  AND m.sent_at >= (($2::date - 31)::timestamp AT TIME ZONE wc.timezone)
		  AND (m.sent_at AT TIME ZONE wc.timezone)::date >= $2::date - 30
		  AND m.sent_at < (($3::date + 1)::timestamp AT TIME ZONE wc.timezone)
	), ` + responseDurationsCTE + `, message_days AS (
		SELECT mc.account_id, mc.day,
		       COUNT(*) FILTER (WHERE mc.direction = 'in') AS messages_in,
		       COUNT(*) FILTER (WHERE mc.direction = 'out') AS messages_out,
		       COUNT(DISTINCT mc.chat_id) AS active_chats,
		       COALESCE(AVG(EXTRACT(EPOCH FROM mc.duration) * 1000000000), 0)::bigint AS avg_response_time,
		       COUNT(mc.duration) AS response_count
		FROM responses mc
		WHERE mc.day BETWEEN $2::date AND $3::date
		GROUP BY mc.account_id, mc.day
	), first_working_contacts AS (
		SELECT DISTINCT ON (wc.contact_id)
		       wc.account_id,
		       (COALESCE(first_message.sent_at, wc.last_message_at) AT TIME ZONE wc.timezone)::date AS day
		FROM working_chats wc
		LEFT JOIN LATERAL (
			SELECT m.sent_at FROM messages m WHERE m.chat_id = wc.id ORDER BY m.sent_at LIMIT 1
		) first_message ON true
		ORDER BY wc.contact_id, COALESCE(first_message.sent_at, wc.last_message_at), wc.id
	), contact_days AS (
		SELECT account_id, day, COUNT(*) AS new_contacts
		FROM first_working_contacts
		WHERE day BETWEEN $2::date AND $3::date AND ($4::bigint IS NULL OR account_id = $4)
		GROUP BY account_id, day
	), effective_account_daily_stats AS (
		SELECT s.account_id, s.day, s.messages_in, s.messages_out, s.active_chats, s.new_contacts, s.avg_response_time,
		       -- A positive legacy average proves at least one response was measured.
		       CASE WHEN s.response_count = 0 AND s.avg_response_time > 0 THEN 1 ELSE s.response_count END AS response_count
		FROM account_daily_stats s
		JOIN accounts a ON a.id = s.account_id AND a.company_id = $1
		WHERE NOT EXISTS (SELECT 1 FROM work_context)
		  AND s.day BETWEEN $2::date AND $3::date AND ($4::bigint IS NULL OR s.account_id = $4)

		UNION ALL

		SELECT COALESCE(m.account_id, c.account_id), COALESCE(m.day, c.day),
		       COALESCE(m.messages_in, 0), COALESCE(m.messages_out, 0), COALESCE(m.active_chats, 0),
		       COALESCE(c.new_contacts, 0), COALESCE(m.avg_response_time, 0), COALESCE(m.response_count, 0)
		FROM message_days m
		FULL JOIN contact_days c ON c.account_id = m.account_id AND c.day = m.day
	)
`
