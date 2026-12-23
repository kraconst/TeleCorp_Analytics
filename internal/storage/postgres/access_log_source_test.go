package postgres_test

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/storage/postgres"
)

// TestAccessLogRejectsUnknownSourceWithoutQuery uses a storage without a DB
// handle, so any issued query would panic.
func TestAccessLogRejectsUnknownSourceWithoutQuery(t *testing.T) {
	logs := postgres.NewAccessLogStorage(nil)
	for _, source := range []domain.AccessSource{"unknown", "Assistant", "assistant ", "assistant:read_messages"} {
		t.Run(string(source), func(t *testing.T) {
			ctx := domain.WithAccessSource(searchUserClaims(context.Background(), 1, 2, domain.RoleOwner, 0), source)
			if err := logs.RecordMessageRead(ctx, 1, 2, 3); !errors.Is(err, domain.ErrValidation) {
				t.Errorf("read error = %v, want %v", err, domain.ErrValidation)
			}
			for _, chatIDs := range [][]int64{{3}, nil} {
				if err := logs.RecordMessageSearch(ctx, 1, 2, chatIDs); !errors.Is(err, domain.ErrValidation) {
					t.Errorf("search %v error = %v, want %v", chatIDs, err, domain.ErrValidation)
				}
			}
		})
	}
}

// TestAccessLogRejectsMCPWithoutTokenWithoutQuery uses a storage without a DB
// handle, so any issued query would panic.
func TestAccessLogRejectsMCPWithoutTokenWithoutQuery(t *testing.T) {
	logs := postgres.NewAccessLogStorage(nil)
	mcp := domain.WithAccessSource(searchUserClaims(context.Background(), 1, 2, domain.RoleOwner, 0), domain.AccessSourceMCP)
	for name, ctx := range map[string]context.Context{
		"no token":       mcp,
		"zero token":     domain.WithAPITokenID(mcp, 0),
		"negative token": domain.WithAPITokenID(mcp, -1),
	} {
		t.Run(name, func(t *testing.T) {
			if err := logs.RecordMessageRead(ctx, 1, 2, 3); !errors.Is(err, domain.ErrValidation) {
				t.Errorf("read error = %v, want %v", err, domain.ErrValidation)
			}
			for _, chatIDs := range [][]int64{{3}, nil} {
				if err := logs.RecordMessageSearch(ctx, 1, 2, chatIDs); !errors.Is(err, domain.ErrValidation) {
					t.Errorf("search %v error = %v, want %v", chatIDs, err, domain.ErrValidation)
				}
			}
		})
	}
}

func TestAccessLogSourcePostgres(t *testing.T) {
	f := newSearchTestDB(t)
	const fixtures = `
		INSERT INTO users (id, company_id, email, password_hash, role, employee_id) VALUES
			(701, 101, 'source-owner@example.test', 'fixture-hash', 'owner', NULL),
			(702, 101, 'source-anna@example.test', 'fixture-hash', 'manager', 201);
		INSERT INTO api_tokens (id, company_id, user_id, name, token_hash, expires_at) VALUES
			(801, 101, 701, 'source token', repeat('a', 64), NOW() + INTERVAL '1 day');
	`
	if _, err := f.db.ExecContext(f.ctx, fixtures); err != nil {
		t.Fatalf("seed access log fixtures: %v", err)
	}
	type sourceLogRow struct {
		searchLogRow
		APITokenID *int64 `db:"api_token_id"`
	}
	tokenID, missingToken := int64(801), searchMissingID
	logs := postgres.NewAccessLogStorage(f.db)
	owner := searchUserClaims(f.ctx, searchCompanyA, searchOwnerUser, domain.RoleOwner, 0)
	anna := searchUserClaims(f.ctx, searchCompanyA, searchAnnaUser, domain.RoleManager, searchAnna)

	for _, tc := range []struct {
		name        string
		source      domain.AccessSource
		token       *int64
		read        string
		search      string
		wantErr     error
		wantForeign error
	}{
		{name: "no source", read: "read_messages", search: "search_messages", wantForeign: domain.ErrForbidden},
		{name: "assistant", source: domain.AccessSourceAssistant, read: "assistant:read_messages", search: "assistant:search_messages", wantForeign: domain.ErrForbidden},
		{name: "mcp", source: domain.AccessSourceMCP, token: &tokenID, read: "mcp:read_messages", search: "mcp:search_messages", wantForeign: domain.ErrForbidden},
		{name: "mcp without token", source: domain.AccessSourceMCP, wantErr: domain.ErrValidation, wantForeign: domain.ErrValidation},
		{name: "mcp with missing token", source: domain.AccessSourceMCP, token: &missingToken, wantErr: domain.ErrNotFound, wantForeign: domain.ErrForbidden},
		{name: "unknown source", source: "unknown", wantErr: domain.ErrValidation, wantForeign: domain.ErrValidation},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ownerCtx, annaCtx := owner, anna
			if tc.source != "" {
				ownerCtx = domain.WithAccessSource(owner, tc.source)
				annaCtx = domain.WithAccessSource(anna, tc.source)
			}
			if tc.token != nil {
				ownerCtx = domain.WithAPITokenID(ownerCtx, *tc.token)
				annaCtx = domain.WithAPITokenID(annaCtx, *tc.token)
			}
			if err := logs.RecordMessageRead(ownerCtx, searchCompanyA, searchOwnerUser, searchChatA); !errors.Is(err, tc.wantErr) {
				t.Fatalf("read error = %v, want %v", err, tc.wantErr)
			}
			if err := logs.RecordMessageSearch(ownerCtx, searchCompanyA, searchOwnerUser, []int64{searchChatB, searchChatA}); !errors.Is(err, tc.wantErr) {
				t.Fatalf("search error = %v, want %v", err, tc.wantErr)
			}
			// A source does not widen access to another manager's chat.
			if err := logs.RecordMessageRead(annaCtx, searchCompanyA, searchAnnaUser, searchChatB); !errors.Is(err, tc.wantForeign) {
				t.Fatalf("foreign read error = %v, want %v", err, tc.wantForeign)
			}
			if err := logs.RecordMessageSearch(annaCtx, searchCompanyA, searchAnnaUser, []int64{searchChatA, searchChatB}); !errors.Is(err, tc.wantForeign) {
				t.Fatalf("foreign search error = %v, want %v", err, tc.wantForeign)
			}

			got := make([]sourceLogRow, 0)
			if err := f.db.SelectContext(f.ctx, &got, `SELECT company_id, user_id, chat_id, action, api_token_id FROM access_logs ORDER BY id`); err != nil {
				t.Fatal(err)
			}
			if _, err := f.db.ExecContext(f.ctx, `DELETE FROM access_logs`); err != nil {
				t.Fatal(err)
			}
			row := func(chatID int64, action string) sourceLogRow {
				entry := searchLogRow{CompanyID: searchCompanyA, UserID: searchOwnerUser, ChatID: chatID, Action: action}
				return sourceLogRow{searchLogRow: entry, APITokenID: tc.token}
			}
			want := make([]sourceLogRow, 0)
			if tc.wantErr == nil {
				want = append(want,
					row(searchChatA, tc.read),
					row(searchChatA, tc.search),
					row(searchChatB, tc.search),
				)
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("access log = %+v, want %+v", got, want)
			}
		})
	}
}
