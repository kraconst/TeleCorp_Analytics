package domain

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

func TestAPITokenJSON(t *testing.T) {
	created := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	expires := created.AddDate(0, 0, 30)
	used := created.Add(time.Hour)
	revoked := created.Add(2 * time.Hour)
	token := APIToken{
		ID:        5,
		CompanyID: 77,
		UserID:    9,
		Name:      "Claude Code",
		TokenHash: "secret-hash",
		ExpiresAt: expires,
		CreatedAt: created,
	}
	usedAndRevoked := token
	usedAndRevoked.LastUsedAt = &used
	usedAndRevoked.RevokedAt = &revoked

	// Точное сравнение также гарантирует отсутствие token_hash и company_id.
	tests := []struct {
		name  string
		token APIToken
		want  string
	}{
		{
			name:  "unset times are null",
			token: token,
			want:  `{"id":5,"user_id":9,"name":"Claude Code","expires_at":"2026-12-31T10:00:00Z","last_used_at":null,"revoked_at":null,"created_at":"2026-12-01T10:00:00Z"}`,
		},
		{
			name:  "all times set",
			token: usedAndRevoked,
			want:  `{"id":5,"user_id":9,"name":"Claude Code","expires_at":"2026-12-31T10:00:00Z","last_used_at":"2026-12-01T11:00:00Z","revoked_at":"2026-12-01T12:00:00Z","created_at":"2026-12-01T10:00:00Z"}`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := json.Marshal(tt.token)
			if err != nil {
				t.Fatalf("json.Marshal: %v", err)
			}
			if string(got) != tt.want {
				t.Fatalf("json = %s, want %s", got, tt.want)
			}
		})
	}
}

func TestAPITokenIDFrom(t *testing.T) {
	bg := context.Background()

	tests := []struct {
		name   string
		ctx    context.Context
		want   int64
		wantOK bool
	}{
		{"absent", bg, 0, false},
		{"zero", WithAPITokenID(bg, 0), 0, false},
		{"negative", WithAPITokenID(bg, -1), 0, false},
		{"set", WithAPITokenID(bg, 12), 12, true},
		{"last value wins", WithAPITokenID(WithAPITokenID(bg, 12), 13), 13, true},
		{"invalid value does not fall back", WithAPITokenID(WithAPITokenID(bg, 12), 0), 0, false},
		{"independent of access source", WithAccessSource(WithAPITokenID(bg, 12), AccessSourceMCP), 12, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := APITokenIDFrom(tt.ctx)
			if got != tt.want || ok != tt.wantOK {
				t.Fatalf("APITokenIDFrom() = (%d, %v), want (%d, %v)", got, ok, tt.want, tt.wantOK)
			}
		})
	}
}

func TestAccessSourceMCP(t *testing.T) {
	got, ok := AccessSourceFrom(WithAccessSource(context.Background(), AccessSourceMCP))
	if got != "mcp" || !ok {
		t.Fatalf("AccessSourceFrom() = (%q, %v), want (\"mcp\", true)", got, ok)
	}
}
