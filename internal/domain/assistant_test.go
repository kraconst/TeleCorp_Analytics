package domain

import (
	"context"
	"encoding/json"
	"testing"
)

func TestCompanyScopeFrom(t *testing.T) {
	bg := context.Background()
	claims := func(companyID int64) AuthClaims {
		return AuthClaims{UserID: 1, CompanyID: companyID, Role: RoleOwner}
	}

	tests := []struct {
		name   string
		ctx    context.Context
		want   int64
		wantOK bool
	}{
		{"absent", bg, 0, false},
		{"explicit scope", WithCompanyScope(bg, 7), 7, true},
		{"zero scope", WithCompanyScope(bg, 0), 0, false},
		{"negative scope", WithCompanyScope(bg, -1), 0, false},
		{"claims only", WithAuthClaims(bg, claims(3)), 3, true},
		{"claims win over later scope", WithCompanyScope(WithAuthClaims(bg, claims(3)), 7), 3, true},
		{"claims win over earlier scope", WithAuthClaims(WithCompanyScope(bg, 7), claims(3)), 3, true},
		{"claims win over invalid scope", WithCompanyScope(WithAuthClaims(bg, claims(3)), 0), 3, true},
		{"invalid claims do not fall back to scope", WithCompanyScope(WithAuthClaims(bg, claims(0)), 7), 0, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := CompanyScopeFrom(tt.ctx)
			if got != tt.want || ok != tt.wantOK {
				t.Fatalf("CompanyScopeFrom() = (%d, %v), want (%d, %v)", got, ok, tt.want, tt.wantOK)
			}
		})
	}
}

func TestAccessSourceFrom(t *testing.T) {
	bg := context.Background()

	tests := []struct {
		name   string
		ctx    context.Context
		want   AccessSource
		wantOK bool
	}{
		{"absent", bg, "", false},
		{"empty", WithAccessSource(bg, ""), "", false},
		{"assistant", WithAccessSource(bg, AccessSourceAssistant), "assistant", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := AccessSourceFrom(tt.ctx)
			if got != tt.want || ok != tt.wantOK {
				t.Fatalf("AccessSourceFrom() = (%q, %v), want (%q, %v)", got, ok, tt.want, tt.wantOK)
			}
		})
	}
}

func TestAssistantAnswerJSON(t *testing.T) {
	tests := []struct {
		name   string
		answer AssistantAnswer
		want   string
	}{
		{
			name:   "empty slices serialize as arrays",
			answer: AssistantAnswer{Chats: []AssistantChatCard{}, ToolsUsed: []string{}},
			want:   `{"answer":"","chats":[],"tools_used":[],"degraded":false,"history_truncated":false}`,
		},
		{
			name: "all fields",
			answer: AssistantAnswer{
				Answer: "Найден один чат",
				Chats: []AssistantChatCard{{
					ID:          7,
					ContactName: "Иван",
					Status:      ChatStatusUnhappy,
					Reason:      "просил скидку",
					URL:         "/chats?view=split",
				}},
				ToolsUsed:        []string{"search_chats"},
				Degraded:         true,
				HistoryTruncated: true,
			},
			want: `{"answer":"Найден один чат","chats":[{"id":7,"contact_name":"Иван","status":"unhappy","reason":"просил скидку","url":"/chats?view=split"}],"tools_used":["search_chats"],"degraded":true,"history_truncated":true}`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := json.Marshal(tt.answer)
			if err != nil {
				t.Fatalf("json.Marshal: %v", err)
			}
			if string(got) != tt.want {
				t.Fatalf("json = %s, want %s", got, tt.want)
			}
		})
	}
}
