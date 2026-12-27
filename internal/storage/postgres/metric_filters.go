package postgres

// Evaluate once per working chat. Keep non-matches until first contact is
// determined across the company, or an older contact could become "new".
// EXISTS avoids multiplying messages for overlapping tags or repeated alerts.
const metricChatMatchesSQL = `(
    (COALESCE(cardinality($8::text[]), 0) = 0 OR c.status = ANY($8))
    AND (COALESCE(cardinality($9::bigint[]), 0) = 0 OR EXISTS (
        SELECT 1 FROM chat_tags link JOIN tags t ON t.id = link.tag_id
        WHERE link.chat_id = c.id AND link.state = 'active'
          AND t.company_id = b.id AND t.id = ANY($9)
    ))
    AND (COALESCE(cardinality($10::text[]), 0) = 0 OR EXISTS (
        SELECT 1 FROM alerts alert
        WHERE alert.company_id = b.id AND alert.chat_id = c.id
          AND alert.type <> 'personal_chat' AND alert.type = ANY($10)
          AND alert.created_at >= b.start_at AND alert.created_at < b.end_at
    ))
)`

// A filtered query is always scoped to assignment history, even if no
// employee or account was selected. It cannot use cached company totals.
const metricUnfilteredSQL = `(
    COALESCE(cardinality($4::bigint[]), 0) = 0 AND COALESCE(cardinality($5::bigint[]), 0) = 0
    AND COALESCE(cardinality($8), 0) = 0 AND COALESCE(cardinality($9), 0) = 0
    AND COALESCE(cardinality($10), 0) = 0
)`
