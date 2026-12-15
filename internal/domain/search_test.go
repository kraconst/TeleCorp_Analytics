package domain

import (
	"encoding/json"
	"testing"
	"time"
)

func TestSearchModeValid(t *testing.T) {
	cases := map[SearchMode]bool{
		SearchModeAuto:     true,
		SearchModeHybrid:   true,
		SearchModeFulltext: true,
		SearchModeVector:   true,
		SearchModePostgres: false,
		"":                 false,
		"elastic":          false,
		"AUTO":             false,
		" auto":            false,
	}
	for mode, want := range cases {
		if got := mode.Valid(); got != want {
			t.Errorf("%q.Valid() = %v, want %v", mode, got, want)
		}
	}
}

func TestMessageSearchResultJSON(t *testing.T) {
	sentAt := time.Date(2026, 12, 1, 10, 0, 30, 0, time.UTC)

	tests := []struct {
		name   string
		result MessageSearchResult
		want   string
	}{
		{
			name: "empty items serialize as array",
			result: MessageSearchResult{
				ModeUsed: SearchModePostgres,
				Degraded: true,
				Items:    []MessageSearchItem{},
			},
			want: `{"mode_used":"postgres","degraded":true,"items":[]}`,
		},
		{
			name: "item fields are snake_case",
			result: MessageSearchResult{
				ModeUsed: SearchModeHybrid,
				Items: []MessageSearchItem{{
					ChatID:      7,
					MessageID:   42,
					AccountID:   3,
					ContactName: "Иван",
					Snippet:     "счёт отправлен",
					SentAt:      sentAt,
					Score:       0.5,
				}},
			},
			want: `{"mode_used":"hybrid","degraded":false,"items":[{"chat_id":7,"message_id":42,"account_id":3,"contact_name":"Иван","snippet":"счёт отправлен","sent_at":"2026-12-01T10:00:30Z","score":0.5}]}`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := json.Marshal(tt.result)
			if err != nil {
				t.Fatalf("json.Marshal: %v", err)
			}
			if string(got) != tt.want {
				t.Fatalf("json = %s, want %s", got, tt.want)
			}
		})
	}
}

func TestReindexResultJSON(t *testing.T) {
	got, err := json.Marshal(ReindexResult{Queued: 3})
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	if want := `{"queued":3}`; string(got) != want {
		t.Fatalf("json = %s, want %s", got, want)
	}
}
