package postgres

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
		SELECT wc.account_id, m.chat_id, m.direction, m.sent_at,
		       (m.sent_at AT TIME ZONE wc.timezone)::date AS day,
		       LAG(m.direction) OVER (
		           PARTITION BY m.chat_id ORDER BY m.sent_at, m.telegram_message_id
		       ) AS previous_direction,
		       COUNT(*) FILTER (WHERE m.direction = 'out') OVER (
		           PARTITION BY m.chat_id ORDER BY m.sent_at, m.telegram_message_id
		           ROWS BETWEEN UNBOUNDED PRECEDING AND 1 PRECEDING
		       ) AS out_before
		FROM working_chats wc
		JOIN messages m ON m.chat_id = wc.id
		WHERE ($4::bigint IS NULL OR wc.account_id = $4)
		  AND m.sent_at >= (($2::date - 30)::timestamp AT TIME ZONE wc.timezone)
		  AND m.sent_at < (($3::date + 1)::timestamp AT TIME ZONE wc.timezone)
	), burst_starts AS (
		SELECT chat_id, out_before, MIN(sent_at) AS first_in_at
		FROM message_context
		WHERE direction = 'in'
		GROUP BY chat_id, out_before
	), message_days AS (
		SELECT mc.account_id, mc.day,
		       COUNT(*) FILTER (WHERE mc.direction = 'in') AS messages_in,
		       COUNT(*) FILTER (WHERE mc.direction = 'out') AS messages_out,
		       COUNT(DISTINCT mc.chat_id) AS active_chats,
		       COALESCE(
		           AVG(EXTRACT(EPOCH FROM (mc.sent_at - bs.first_in_at)) * 1000000000)
		           FILTER (WHERE mc.direction = 'out' AND mc.previous_direction = 'in' AND mc.sent_at >= bs.first_in_at),
		           0
		       )::bigint AS avg_response_time
		FROM message_context mc
		LEFT JOIN burst_starts bs ON bs.chat_id = mc.chat_id AND bs.out_before = mc.out_before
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
		SELECT s.account_id, s.day, s.messages_in, s.messages_out, s.active_chats, s.new_contacts, s.avg_response_time
		FROM account_daily_stats s
		JOIN accounts a ON a.id = s.account_id AND a.company_id = $1
		WHERE NOT EXISTS (SELECT 1 FROM work_context)
		  AND s.day BETWEEN $2::date AND $3::date AND ($4::bigint IS NULL OR s.account_id = $4)

		UNION ALL

		SELECT COALESCE(m.account_id, c.account_id), COALESCE(m.day, c.day),
		       COALESCE(m.messages_in, 0), COALESCE(m.messages_out, 0), COALESCE(m.active_chats, 0),
		       COALESCE(c.new_contacts, 0), COALESCE(m.avg_response_time, 0)
		FROM message_days m
		FULL JOIN contact_days c ON c.account_id = m.account_id AND c.day = m.day
	)
`
