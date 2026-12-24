package postgres_test

import (
	"context"
	"database/sql/driver"
	"errors"
	"io"
	"reflect"
	"testing"

	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/storage/postgres"
)

// TestFindNamesInTextWithoutQuery uses a storage without a DB handle, so any issued query would panic.
func TestFindNamesInTextWithoutQuery(t *testing.T) {
	contacts := postgres.NewContactStorage(nil)
	background := context.Background()
	owner := searchUserClaims(background, 1, 2, domain.RoleOwner, 0)
	for _, tc := range []struct {
		name      string
		ctx       context.Context
		companyID int64
		text      string
		want      error
	}{
		{"zero company", background, 0, "Иван", domain.ErrValidation},
		{"negative company", background, -1, "", domain.ErrValidation},
		{"foreign owner", owner, 2, "Иван", domain.ErrForbidden},
		{"foreign owner, empty text", owner, 2, "", domain.ErrForbidden},
		{"foreign manager", searchUserClaims(background, 1, 2, domain.RoleManager, 3), 2, "Иван", domain.ErrForbidden},
		{"manager without employee", searchUserClaims(background, 1, 2, domain.RoleManager, 0), 1, "Иван", domain.ErrForbidden},
		{"empty text", owner, 1, "", nil},
		{"empty text without claims", background, 1, "", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := contacts.FindNamesInText(tc.ctx, tc.companyID, tc.text)
			if !errors.Is(err, tc.want) {
				t.Fatalf("error = %v, want %v", err, tc.want)
			}
			if tc.want == nil && (got == nil || len(got) != 0) {
				t.Fatalf("names = %#v, want empty non-nil slice", got)
			}
		})
	}
}

// failingRows returns its rows and then err instead of io.EOF.
type failingRows struct {
	mockRows
	err    error
	closed bool
}

func (r *failingRows) Next(dest []driver.Value) error {
	if err := r.mockRows.Next(dest); !errors.Is(err, io.EOF) {
		return err
	}
	return r.err
}

func (r *failingRows) Close() error {
	r.closed = true
	return nil
}

// contactNamesMock returns a storage over the mock driver and a setter of its query handler.
func contactNamesMock(t *testing.T) (*postgres.ContactStorage, func(func(string, []driver.Value) (driver.Rows, error))) {
	db, mock := setupMockDB(t)
	setHandler := func(handler func(string, []driver.Value) (driver.Rows, error)) {
		mock.mu.Lock()
		defer mock.mu.Unlock()
		mock.queryHandler = handler
	}
	t.Cleanup(func() {
		setHandler(nil)
		_ = db.Close()
	})
	return postgres.NewContactStorage(db), setHandler
}

func contactNameRows(contacts [][2]string) mockRows {
	rows := mockRows{cols: []string{"name", "username"}}
	for _, contact := range contacts {
		rows.vals = append(rows.vals, []driver.Value{contact[0], contact[1]})
	}
	return rows
}

func TestFindNamesInTextMatching(t *testing.T) {
	storage, setHandler := contactNamesMock(t)
	const special = `50%_off C:\new O'Neil`
	for _, tc := range []struct {
		name     string
		contacts [][2]string
		text     string
		want     []string
	}{
		{"full name and its words", [][2]string{{"Иван Петров", ""}}, "Иван Петров и снова Иван Петров", []string{"Иван", "Иван Петров", "Петров"}},
		{"word next to punctuation", [][2]string{{"Иван Петров", ""}}, "что ответил «Петров»?", []string{"Петров"}},
		{"part of a hyphenated name", [][2]string{{"Анна-Мария", ""}}, "Звонила Анна", []string{"Анна"}},
		{"hyphenated name", [][2]string{{"Анна-Мария", ""}}, "Звонила Анна-Мария", []string{"Анна", "Анна-Мария", "Мария"}},
		{"brackets", [][2]string{{"Пётр (склад)", ""}}, "Пётр, склад", []string{"Пётр", "склад"}},
		{"emoji", [][2]string{{"Иван🔥", ""}}, "Что написал Иван", []string{"Иван"}},
		{"combining mark belongs to the word", [][2]string{{"Андреи\u0306 Котов", ""}}, "Андреи\u0306", []string{"Андреи\u0306"}},
		{"word without its combining mark", [][2]string{{"Андреи\u0306 Котов", ""}}, "Андреи", []string{}},
		{"non-ASCII spaces", [][2]string{{"Ольга\u00A0Ким\u2003Юрьевна", ""}}, "Ольга, Ким, Юрьевна", []string{"Ким", "Ольга", "Юрьевна"}},
		{"word of digits", [][2]string{{"Клиент 2024", ""}}, "Отчёт за 2024 год", []string{}},
		{"word of letters and digits", [][2]string{{"Клиент Цех42", ""}}, "Что с Цех42?", []string{"Цех42"}},
		{"short words", [][2]string{{"Ян Ли", ""}}, "Ян или Ли", []string{}},
		{"short full name", [][2]string{{"Ли", ""}, {"Ян Ли", ""}}, "Ян Ли", []string{"Ли", "Ян Ли"}},
		{"one-character and blank values", [][2]string{{"Я", "z"}, {"", ""}, {"   ", "  "}}, "Я, z,    конец", []string{}},
		{"full name is trimmed", [][2]string{{" \tЯн Ли\u00A0", ""}}, "Ян Ли", []string{"Ян Ли"}},
		{"double space, collapsed in text", [][2]string{{"Ян  Ли", ""}}, "Ян Ли", []string{"Ян Ли"}},
		{"double space, raw in text", [][2]string{{"Ян  Ли", ""}}, "Ян  Ли", []string{"Ян  Ли"}},
		{"double space, both forms in text", [][2]string{{"Ян  Ли", ""}}, "Ян  Ли, Ян Ли", []string{"Ян  Ли", "Ян Ли"}},
		{"tab, collapsed in text", [][2]string{{"Ян\tЛи", ""}}, "Ян Ли", []string{"Ян Ли"}},
		{"no-break space, collapsed in text", [][2]string{{"Ян\u00A0Ли", ""}}, "Ян Ли", []string{"Ян Ли"}},
		{"equal forms are not repeated", [][2]string{{"Ян Ли", ""}, {"Ян  Ли", ""}}, "Ян Ли", []string{"Ян Ли"}},
		{"username", [][2]string{{"Иван Петров", "ivan_p"}}, "напиши @ivan_p", []string{"ivan_p"}},
		{"short username", [][2]string{{"Иван Петров", "yl"}}, "(yl)", []string{"yl"}},
		{"part of a username", [][2]string{{"Иван Петров", "ivan_p"}}, "напиши ivan", []string{}},
		{"case-sensitive", [][2]string{{"Иван Петров", "ivan_p"}}, "иван ПЕТРОВ IVAN_P", []string{}},
		{"word inside another word", [][2]string{{"Иван Петров", ""}}, "Передай Ивану", []string{}},
		{"duplicates", [][2]string{{"Иван Петров", "Иван"}, {"Иван Сидоров", ""}, {"Иван", ""}}, "Иван", []string{"Иван"}},
		{"special characters", [][2]string{{special, ""}}, "скидка " + special, []string{special, "Neil", "_off", "new"}},
		{"special characters are not patterns", [][2]string{{".*", "a_c"}, {"50%", ""}}, "abc 500", []string{}},
		{"special characters are literal", [][2]string{{".*", ""}}, "a.*b", []string{".*"}},
		{"NUL and invalid UTF-8 in text", [][2]string{{"Иван Петров", ""}}, "Иван\x00Петров\xff", []string{"Иван", "Петров"}},
		{"blank text", [][2]string{{"Иван Петров", ""}}, " \n\t", []string{}},
		{"no contacts", nil, "Иван", []string{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setHandler(func(string, []driver.Value) (driver.Rows, error) {
				rows := contactNameRows(tc.contacts)
				return &rows, nil
			})
			got, err := storage.FindNamesInText(context.Background(), 1, tc.text)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("names = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestFindNamesInTextQueryAndErrors(t *testing.T) {
	storage, setHandler := contactNamesMock(t)

	// Only the company ID is sent to the database; the text stays in the process.
	setHandler(func(_ string, args []driver.Value) (driver.Rows, error) {
		if want := []driver.Value{int64(7)}; !reflect.DeepEqual(args, want) {
			t.Errorf("arguments = %v, want %v", args, want)
		}
		rows := contactNameRows(nil)
		return &rows, nil
	})
	if _, err := storage.FindNamesInText(context.Background(), 7, "Иван"); err != nil {
		t.Fatal(err)
	}

	wantErr := errors.New("connection lost")
	setHandler(func(string, []driver.Value) (driver.Rows, error) { return nil, wantErr })
	if names, err := storage.FindNamesInText(context.Background(), 7, "Иван"); !errors.Is(err, wantErr) || names != nil {
		t.Fatalf("query: names = %q, error = %v, want %v", names, err, wantErr)
	}

	// A partial list would leave names unhidden, so an error in the middle discards it.
	rows := &failingRows{mockRows: contactNameRows([][2]string{{"Иван", ""}}), err: wantErr}
	setHandler(func(string, []driver.Value) (driver.Rows, error) { return rows, nil })
	if names, err := storage.FindNamesInText(context.Background(), 7, "Иван"); !errors.Is(err, wantErr) || names != nil {
		t.Fatalf("iteration: names = %q, error = %v, want %v", names, err, wantErr)
	}
	if !rows.closed {
		t.Fatal("rows were not closed")
	}

	scanRows := &failingRows{mockRows: mockRows{cols: []string{"name", "username"}, vals: [][]driver.Value{{"Иван", nil}}}, err: io.EOF}
	setHandler(func(string, []driver.Value) (driver.Rows, error) { return scanRows, nil })
	if names, err := storage.FindNamesInText(context.Background(), 7, "Иван"); err == nil || names != nil {
		t.Fatalf("scan: names = %q, error = %v, want an error", names, err)
	}
	if !scanRows.closed {
		t.Fatal("rows were not closed after a scan error")
	}
}

func TestFindNamesInTextPostgres(t *testing.T) {
	ctx, db := newAuthTestDB(t)
	if _, err := db.ExecContext(ctx, `
		INSERT INTO companies (id, name) VALUES (1, 'First'), (2, 'Second');
		INSERT INTO employees (id, company_id, name, is_active) VALUES (10, 1, 'Manager', true);
		INSERT INTO contacts (company_id, telegram_user_id, name, username) VALUES
			(1, 1001, 'Иван Петров', 'ivan_petrov'),
			(1, 1002, 'Анна-Мария', ''),
			(2, 1003, 'Чужой Клиент', 'foreign_user'),
			(2, 1004, 'Иван Посторонний', '');
	`); err != nil {
		t.Fatalf("seed: %v", err)
	}
	contacts := postgres.NewContactStorage(db)
	owner := searchUserClaims(ctx, 1, 100, domain.RoleOwner, 0)
	// Company 1 has no chats, so none of its contacts are visible to the manager.
	manager := searchUserClaims(ctx, 1, 101, domain.RoleManager, 10)
	if visible, err := contacts.ListByCompany(manager, 1); err != nil || len(visible) != 0 {
		t.Fatalf("visible contacts = %v, %v, want none", visible, err)
	}

	const text = "Иван Петров (ivan_petrov), Анна, Чужой Клиент, foreign_user, Посторонний"
	want := []string{"ivan_petrov", "Анна", "Иван", "Иван Петров", "Петров"}
	for name, userCtx := range map[string]context.Context{"owner": owner, "manager": manager} {
		t.Run(name, func(t *testing.T) {
			got, err := contacts.FindNamesInText(userCtx, 1, text)
			if err != nil || !reflect.DeepEqual(got, want) {
				t.Fatalf("names = %q, %v, want %q", got, err, want)
			}
			if _, err := contacts.FindNamesInText(userCtx, 2, text); !errors.Is(err, domain.ErrForbidden) {
				t.Fatalf("foreign company error = %v, want %v", err, domain.ErrForbidden)
			}
		})
	}

	t.Run("canceled context", func(t *testing.T) {
		canceled, cancel := context.WithCancel(owner)
		cancel()
		if got, err := contacts.FindNamesInText(canceled, 1, text); !errors.Is(err, context.Canceled) || got != nil {
			t.Fatalf("names = %q, error = %v, want context.Canceled", got, err)
		}
	})
}
