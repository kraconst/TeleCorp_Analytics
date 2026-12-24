package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/iotest"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/requestid"
)

const (
	ownerTool = "get_dashboard_stats"
	userHead  = "X-Test-User"
)

var allTools = []string{"search_chats", "search_messages", "get_chat_details", "list_alerts", ownerTool}

type callRecord struct {
	name, args string
	claims     domain.AuthClaims
	source     domain.AccessSource
	tokenID    int64
}

// fakeCatalog повторяет контракт readtools.Catalog и записывает обращения.
type fakeCatalog struct {
	list func(ctx context.Context) []domain.ToolSpec
	call func(ctx context.Context, name string, args json.RawMessage) (domain.ToolResult, error)

	mu    sync.Mutex
	lists []callRecord
	calls []callRecord
}

func record(ctx context.Context, name string, args json.RawMessage) callRecord {
	rec := callRecord{name: name, args: string(args)}
	rec.claims, _ = domain.AuthClaimsFrom(ctx)
	rec.source, _ = domain.AccessSourceFrom(ctx)
	rec.tokenID, _ = domain.APITokenIDFrom(ctx)
	return rec
}

func (c *fakeCatalog) List(ctx context.Context) []domain.ToolSpec {
	c.mu.Lock()
	c.lists = append(c.lists, record(ctx, "", nil))
	c.mu.Unlock()
	if c.list != nil {
		return c.list(ctx)
	}
	claims, _ := domain.AuthClaimsFrom(ctx)
	var specs []domain.ToolSpec
	for _, name := range allTools {
		if name != ownerTool || claims.Role == domain.RoleOwner {
			specs = append(specs, testSpec(name))
		}
	}
	return specs
}

func (c *fakeCatalog) Call(ctx context.Context, name string, args json.RawMessage) (domain.ToolResult, error) {
	c.mu.Lock()
	c.calls = append(c.calls, record(ctx, name, args))
	c.mu.Unlock()
	if c.call != nil {
		return c.call(ctx, name, args)
	}
	claims, _ := domain.AuthClaimsFrom(ctx)
	if !slices.Contains(allTools, name) {
		return domain.ToolResult{}, fmt.Errorf("%w: unknown tool %q", domain.ErrValidation, name)
	}
	if name == ownerTool && claims.Role != domain.RoleOwner {
		return domain.ToolResult{}, fmt.Errorf("%w: internal reason", domain.ErrForbidden)
	}
	return domain.ToolResult{
		Content:         json.RawMessage(fmt.Sprintf(`{"tool":%q,"user":%d}`, name, claims.UserID)),
		SensitiveValues: []string{"СЕКРЕТНОЕ ИМЯ"},
	}, nil
}

func (c *fakeCatalog) counts() (lists, calls int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.lists), len(c.calls)
}

func testSpec(name string) domain.ToolSpec {
	return domain.ToolSpec{
		Name: name, Description: "Описание " + name,
		InputSchema: json.RawMessage(`{"type":"object","properties":{"` + name + `":{"type":"string"}},"additionalProperties":false}`),
	}
}

func ownerClaims(userID int64) domain.AuthClaims {
	return domain.AuthClaims{UserID: userID, CompanyID: 1, Role: domain.RoleOwner}
}

func managerClaims(userID, employeeID int64) domain.AuthClaims {
	return domain.AuthClaims{UserID: userID, CompanyID: 1, Role: domain.RoleManager, EmployeeID: &employeeID}
}

// lockedBuffer — лог, который пишут горутины сервера, а читает тест.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type testServer struct {
	*httptest.Server
	log *lockedBuffer
}

// newServer заменяет handler-слой: auth заполняет контекст запроса.
func newServer(t *testing.T, catalog Catalog, timeout time.Duration, auth func(*http.Request) context.Context) testServer {
	t.Helper()
	log := &lockedBuffer{}
	h := NewHandler(catalog, Options{ToolTimeout: timeout, Logger: slog.New(slog.NewJSONHandler(log, nil))})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.ServeHTTP(w, r.WithContext(auth(r)))
	}))
	t.Cleanup(srv.Close)
	return testServer{Server: srv, log: log}
}

// as аутентифицирует все запросы как одного пользователя; ID токена = 1000 + ID пользователя.
func as(claims domain.AuthClaims) func(*http.Request) context.Context {
	return func(r *http.Request) context.Context { return authenticated(r.Context(), claims) }
}

func authenticated(ctx context.Context, claims domain.AuthClaims) context.Context {
	return domain.WithAPITokenID(domain.WithAuthClaims(ctx, claims), 1000+claims.UserID)
}

type headerTransport struct{ user string }

func (t headerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set(userHead, t.user)
	return http.DefaultTransport.RoundTrip(r)
}

func connect(t *testing.T, srv testServer, user string) *sdk.ClientSession {
	t.Helper()
	session, err := dial(t.Context(), srv, user)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(func() { _ = session.Close() })
	return session
}

func dial(ctx context.Context, srv testServer, user string) (*sdk.ClientSession, error) {
	client := sdk.NewClient(&sdk.Implementation{Name: "test", Version: "1"}, nil)
	return client.Connect(ctx, &sdk.StreamableClientTransport{
		Endpoint: srv.URL, HTTPClient: &http.Client{Transport: headerTransport{user}}, MaxRetries: -1,
	}, nil)
}

func callTool(t *testing.T, session *sdk.ClientSession, name string, args any) (string, bool) {
	t.Helper()
	result, err := session.CallTool(t.Context(), &sdk.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: protocol error: %v", name, err)
	}
	return resultText(t, result), result.IsError
}

func resultText(t *testing.T, result *sdk.CallToolResult) string {
	t.Helper()
	if len(result.Content) != 1 {
		t.Fatalf("content = %+v, want one item", result.Content)
	}
	text, ok := result.Content[0].(*sdk.TextContent)
	if !ok || !json.Valid([]byte(text.Text)) {
		t.Fatalf("content = %+v, want JSON text", result.Content[0])
	}
	return text.Text
}

func toolNames(t *testing.T, session *sdk.ClientSession) []string {
	t.Helper()
	list, err := session.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatalf("tools/list: %v", err)
	}
	names := make([]string, 0, len(list.Tools))
	for _, tool := range list.Tools {
		names = append(names, tool.Name)
	}
	return names
}

func post(t *testing.T, srv testServer, body string) (*http.Response, string) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp, string(data)
}

func TestInitialize(t *testing.T) {
	srv := newServer(t, &fakeCatalog{}, 0, as(ownerClaims(1)))
	init := connect(t, srv, "").InitializeResult()
	if init.ServerInfo.Name != serverName {
		t.Errorf("server info = %+v", init.ServerInfo)
	}
	caps := init.Capabilities
	if caps.Tools == nil || caps.Tools.ListChanged || caps.Logging != nil || caps.Prompts != nil || caps.Resources != nil {
		t.Errorf("capabilities = %+v, want only static tools", caps)
	}

	resp, body := post(t, srv, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"x","version":"1"}}}`)
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "application/json" || !json.Valid([]byte(body)) {
		t.Errorf("status %d, content type %q, body %s", resp.StatusCode, resp.Header.Get("Content-Type"), body)
	}
	if id := resp.Header.Get("Mcp-Session-Id"); id != "" {
		t.Errorf("stateless server issued session id %q", id)
	}
}

func TestListToolsFollowsCallerRights(t *testing.T) {
	for _, tc := range []struct {
		name   string
		claims domain.AuthClaims
		want   []string
	}{
		{"owner", ownerClaims(1), allTools},
		{"manager", managerClaims(2, 10), allTools[:4]},
	} {
		t.Run(tc.name, func(t *testing.T) {
			session := connect(t, newServer(t, &fakeCatalog{}, 0, as(tc.claims)), "")
			list, err := session.ListTools(t.Context(), nil)
			if err != nil {
				t.Fatal(err)
			}
			if len(list.Tools) != len(tc.want) || list.NextCursor != "" {
				t.Fatalf("got %d tools, cursor %q, want %d", len(list.Tools), list.NextCursor, len(tc.want))
			}
			for i, tool := range list.Tools {
				want := testSpec(tc.want[i])
				var gotSchema, wantSchema any
				raw, err := json.Marshal(tool.InputSchema)
				if err := errors.Join(err, json.Unmarshal(raw, &gotSchema), json.Unmarshal(want.InputSchema, &wantSchema)); err != nil {
					t.Fatal(err)
				}
				if tool.Name != want.Name || tool.Description != want.Description || fmt.Sprint(gotSchema) != fmt.Sprint(wantSchema) {
					t.Errorf("tool %d = %+v, want %+v", i, tool, want)
				}
				if tool.Annotations == nil || !tool.Annotations.ReadOnlyHint {
					t.Errorf("%s is not marked read-only", tool.Name)
				}
			}
		})
	}
}

func TestListToolsEmptyIsArray(t *testing.T) {
	catalog := &fakeCatalog{list: func(context.Context) []domain.ToolSpec { return nil }}
	_, body := post(t, newServer(t, catalog, 0, as(ownerClaims(1))), `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	if !strings.Contains(body, `"tools":[]`) {
		t.Errorf("body = %s", body)
	}
}

func TestCallToolPassesRequestToCatalog(t *testing.T) {
	catalog := &fakeCatalog{}
	claims := ownerClaims(7)
	srv := newServer(t, catalog, 0, as(claims))
	session := connect(t, srv, "")
	for _, name := range allTools {
		text, isError := callTool(t, session, name, map[string]any{"arg": name})
		if want := fmt.Sprintf(`{"tool":%q,"user":7}`, name); isError || text != want {
			t.Errorf("%s: isError=%v, text %s, want %s", name, isError, text, want)
		}
	}
	toolNames(t, session)

	for i, rec := range catalog.calls {
		if rec.name != allTools[i] || rec.args != fmt.Sprintf(`{"arg":%q}`, allTools[i]) {
			t.Errorf("call %d = %s(%s)", i, rec.name, rec.args)
		}
	}
	if len(catalog.calls) != len(allTools) || len(catalog.lists) != 1 {
		t.Fatalf("%d calls, %d lists", len(catalog.calls), len(catalog.lists))
	}
	for _, rec := range append(catalog.calls, catalog.lists...) {
		if rec.source != domain.AccessSourceMCP || rec.tokenID != 1007 || rec.claims != claims {
			t.Errorf("%q: source %q, token %d, claims %+v", rec.name, rec.source, rec.tokenID, rec.claims)
		}
	}

	_, body := post(t, srv, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"search_chats"}}`)
	if !strings.Contains(body, "search_chats") || strings.Contains(body, "СЕКРЕТНОЕ") {
		t.Errorf("body = %s, want content without sensitive values", body)
	}
}

func TestToolErrors(t *testing.T) {
	const secret = "dial tcp 10.0.0.5: секрет"
	for _, tc := range []struct {
		name, tool string
		err        error
		want       string
		wantLog    string
	}{
		{name: "owner-only tool", tool: ownerTool, want: "forbidden: the user has no access to this tool or data"},
		{name: "unknown tool", tool: "drop_tables", want: `validation error: unknown tool "drop_tables"`},
		{name: "invalid arguments", tool: "search_chats", err: fmt.Errorf("%w: argument \"limit\" is wrong", domain.ErrValidation), want: `validation error: argument "limit" is wrong`},
		{name: "not found", tool: "get_chat_details", err: fmt.Errorf("%w: %s", domain.ErrNotFound, secret), want: "not found"},
		{name: "unavailable", tool: "search_messages", err: fmt.Errorf("%w: %s", domain.ErrUnavailable, secret), want: "tool is temporarily unavailable", wantLog: "MCP tool unavailable"},
		{name: "internal", tool: "search_chats", err: errors.New(secret), want: "tool failed", wantLog: "MCP tool failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			catalog := &fakeCatalog{}
			if tc.err != nil {
				catalog.call = func(context.Context, string, json.RawMessage) (domain.ToolResult, error) {
					return domain.ToolResult{}, tc.err
				}
			}
			srv := newServer(t, catalog, 0, func(r *http.Request) context.Context {
				return requestid.WithContext(authenticated(r.Context(), managerClaims(2, 10)), "req-1")
			})
			session := connect(t, srv, "")
			text, isError := callTool(t, session, tc.tool, map[string]any{"query": "АРГУМЕНТ"})
			var payload map[string]string
			if err := json.Unmarshal([]byte(text), &payload); err != nil {
				t.Fatal(err)
			}
			want := tc.want
			if detail, ok := strings.CutPrefix(want, "validation error"); ok {
				want = domain.ErrValidation.Error() + detail
			}
			if !isError || len(payload) != 1 || payload["error"] != want {
				t.Errorf("isError=%v, payload %v, want error %q", isError, payload, want)
			}

			log := srv.log.String()
			if strings.Contains(log, "АРГУМЕНТ") {
				t.Errorf("log contains tool arguments: %s", log)
			}
			if tc.wantLog == "" && log != "" {
				t.Errorf("unexpected log: %s", log)
			}
			if tc.wantLog != "" {
				for _, part := range []string{tc.wantLog, tc.tool, `"request_id":"req-1"`, `"company_id":1`, `"user_id":2`, `"api_token_id":1002`} {
					if !strings.Contains(log, part) {
						t.Errorf("log %s does not contain %s", log, part)
					}
				}
			}
			if names := toolNames(t, session); len(names) != 4 {
				t.Errorf("session is broken after the error: tools %v", names)
			}
		})
	}
}

func TestPanicIsContained(t *testing.T) {
	var panicValue any
	catalog := &fakeCatalog{
		call: func(context.Context, string, json.RawMessage) (domain.ToolResult, error) { panic(panicValue) },
		list: func(context.Context) []domain.ToolSpec { panic(panicValue) },
	}
	srv := newServer(t, catalog, 0, as(ownerClaims(1)))
	session := connect(t, srv, "")

	panicValue = "СЕКРЕТ В ПАНИКЕ"
	// Второй вызов проверяет, что после паники сервер продолжает отвечать.
	for range 2 {
		if text, isError := callTool(t, session, "search_chats", nil); !isError || text != `{"error":"tool failed"}` {
			t.Fatalf("isError=%v, text %s", isError, text)
		}
	}
	_, err := session.ListTools(t.Context(), nil)
	var rpcErr *jsonrpc.Error
	if !errors.As(err, &rpcErr) || rpcErr.Code != jsonrpc.CodeInternalError || strings.Contains(err.Error(), "СЕКРЕТ") {
		t.Errorf("tools/list error = %v", err)
	}
	log := srv.log.String()
	if strings.Count(log, "MCP handler panic") != 3 || !strings.Contains(log, "handler_test.go") || strings.Contains(log, "СЕКРЕТ") {
		t.Errorf("log = %s", log)
	}
}

func TestRuntimePanicIsLogged(t *testing.T) {
	catalog := &fakeCatalog{call: func(_ context.Context, _ string, args json.RawMessage) (domain.ToolResult, error) {
		return domain.ToolResult{Content: args[len(args)+1:]}, nil
	}}
	srv := newServer(t, catalog, 0, as(ownerClaims(1)))
	if _, isError := callTool(t, connect(t, srv, ""), "search_chats", nil); !isError {
		t.Error("panic was reported as success")
	}
	if log := srv.log.String(); !strings.Contains(log, "slice bounds out of range") {
		t.Errorf("log = %s", log)
	}
}

func TestToolTimeout(t *testing.T) {
	catalog := &fakeCatalog{call: func(ctx context.Context, _ string, _ json.RawMessage) (domain.ToolResult, error) {
		<-ctx.Done()
		return domain.ToolResult{}, fmt.Errorf("query: %w", ctx.Err())
	}}
	srv := newServer(t, catalog, 20*time.Millisecond, as(ownerClaims(1)))
	session := connect(t, srv, "")
	if text, isError := callTool(t, session, "search_chats", nil); !isError || text != `{"error":"tool timed out"}` {
		t.Errorf("isError=%v, text %s", isError, text)
	}
	if log := srv.log.String(); !strings.Contains(log, "MCP tool timed out") {
		t.Errorf("log = %s", log)
	}
	if len(toolNames(t, session)) != len(allTools) {
		t.Error("session is broken after the timeout")
	}
}

func TestDefaultTimeout(t *testing.T) {
	var left time.Duration
	catalog := &fakeCatalog{call: func(ctx context.Context, _ string, _ json.RawMessage) (domain.ToolResult, error) {
		deadline, _ := ctx.Deadline()
		left = time.Until(deadline)
		return domain.ToolResult{Content: json.RawMessage(`{}`)}, nil
	}}
	callTool(t, connect(t, newServer(t, catalog, 0, as(ownerClaims(1))), ""), "search_chats", nil)
	if left <= 0 || left > DefaultToolTimeout {
		t.Errorf("time left = %s, want within %s", left, DefaultToolTimeout)
	}
}

func TestClientDisconnectCancelsTool(t *testing.T) {
	started, stopped := make(chan struct{}), make(chan error, 1)
	catalog := &fakeCatalog{call: func(ctx context.Context, _ string, _ json.RawMessage) (domain.ToolResult, error) {
		close(started)
		<-ctx.Done()
		stopped <- ctx.Err()
		return domain.ToolResult{}, ctx.Err()
	}}
	srv := newServer(t, catalog, time.Hour, as(ownerClaims(1)))

	ctx, cancel := context.WithCancel(t.Context())
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL,
		strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"search_chats"}}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	done := make(chan error, 1)
	go func() {
		resp, err := srv.Client().Do(req)
		if err == nil {
			err = errors.Join(errors.New("got a response"), resp.Body.Close())
		}
		done <- err
	}()
	<-started
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Errorf("client error = %v", err)
	}
	if err := <-stopped; !errors.Is(err, context.Canceled) {
		t.Errorf("tool context error = %v", err)
	}
	// Close ждёт завершения обработчика запроса.
	srv.Close()
	if log := srv.log.String(); log != "" {
		t.Errorf("disconnect must not be logged: %s", log)
	}
}

func TestUnauthenticatedRequestIsRejected(t *testing.T) {
	const token = int64(5)
	for name, auth := range map[string]func(context.Context) context.Context{
		"no claims": func(ctx context.Context) context.Context { return domain.WithAPITokenID(ctx, token) },
		"company scope only": func(ctx context.Context) context.Context {
			return domain.WithAPITokenID(domain.WithCompanyScope(ctx, 1), token)
		},
		"no user": func(ctx context.Context) context.Context {
			return domain.WithAPITokenID(domain.WithAuthClaims(ctx, ownerClaims(0)), token)
		},
		"no company": func(ctx context.Context) context.Context {
			return domain.WithAPITokenID(domain.WithAuthClaims(ctx, domain.AuthClaims{UserID: 1, Role: domain.RoleOwner}), token)
		},
		"no token id": func(ctx context.Context) context.Context { return domain.WithAuthClaims(ctx, ownerClaims(1)) },
		"zero token id": func(ctx context.Context) context.Context {
			return domain.WithAPITokenID(domain.WithAuthClaims(ctx, ownerClaims(1)), 0)
		},
	} {
		t.Run(name, func(t *testing.T) {
			catalog := &fakeCatalog{}
			srv := newServer(t, catalog, 0, func(r *http.Request) context.Context { return auth(r.Context()) })
			for _, body := range []string{
				`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`,
				`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"search_chats"}}`,
			} {
				resp, got := post(t, srv, body)
				if resp.StatusCode != http.StatusUnauthorized || resp.Header.Get("WWW-Authenticate") != "Bearer" || got != `{"error":"unauthorized"}` {
					t.Errorf("status %d, headers %v, body %s", resp.StatusCode, resp.Header, got)
				}
			}
			if lists, calls := catalog.counts(); lists+calls != 0 {
				t.Errorf("catalog was used: %d lists, %d calls", lists, calls)
			}
		})
	}
}

func TestRightsAreReadOnEveryRequest(t *testing.T) {
	var manager atomic.Bool
	srv := newServer(t, &fakeCatalog{}, 0, func(r *http.Request) context.Context {
		if manager.Load() {
			return authenticated(r.Context(), managerClaims(1, 10))
		}
		return authenticated(r.Context(), ownerClaims(1))
	})
	session := connect(t, srv, "")
	if _, isError := callTool(t, session, ownerTool, nil); isError {
		t.Fatal("owner was refused")
	}
	manager.Store(true)
	if _, isError := callTool(t, session, ownerTool, nil); !isError {
		t.Error("the same session kept owner rights")
	}
	if names := toolNames(t, session); slices.Contains(names, ownerTool) {
		t.Errorf("tools = %v", names)
	}
}

func TestParallelUsersDoNotMix(t *testing.T) {
	const users, rounds = 8, 10
	srv := newServer(t, &fakeCatalog{}, 0, func(r *http.Request) context.Context {
		var id int64
		if _, err := fmt.Sscan(r.Header.Get(userHead), &id); err != nil {
			return r.Context()
		}
		if id%2 == 0 {
			return authenticated(r.Context(), managerClaims(id, id))
		}
		return authenticated(r.Context(), ownerClaims(id))
	})
	check := func(id int) error {
		session, err := dial(t.Context(), srv, fmt.Sprint(id))
		if err != nil {
			return err
		}
		defer func() { _ = session.Close() }()
		owner := id%2 == 1
		for range rounds {
			list, err := session.ListTools(t.Context(), nil)
			if err != nil {
				return err
			}
			if got := len(list.Tools) == len(allTools); got != owner {
				return fmt.Errorf("user %d sees %d tools", id, len(list.Tools))
			}
			stats, err := session.CallTool(t.Context(), &sdk.CallToolParams{Name: ownerTool})
			if err != nil {
				return err
			}
			if stats.IsError == owner {
				return fmt.Errorf("user %d: owner tool isError=%v", id, stats.IsError)
			}
			chats, err := session.CallTool(t.Context(), &sdk.CallToolParams{Name: "search_chats"})
			if err != nil {
				return err
			}
			text, ok := chats.Content[0].(*sdk.TextContent)
			if want := fmt.Sprintf(`{"tool":"search_chats","user":%d}`, id); !ok || text.Text != want {
				return fmt.Errorf("user %d got %+v", id, chats.Content[0])
			}
		}
		return nil
	}
	errs := make(chan error, users)
	for id := 1; id <= users; id++ {
		go func() { errs <- check(id) }()
	}
	for range users {
		if err := <-errs; err != nil {
			t.Error(err)
		}
	}
}

// servePOST вызывает обработчик без сети, чтобы тест управлял чтением тела.
func servePOST(t *testing.T, catalog Catalog, body io.Reader, version string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequestWithContext(authenticated(t.Context(), ownerClaims(1)), http.MethodPost, "/mcp", body)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if version != "" {
		req.Header.Set("MCP-Protocol-Version", version)
	}
	res := httptest.NewRecorder()
	NewHandler(catalog, Options{Logger: slog.New(slog.DiscardHandler)}).ServeHTTP(res, req)
	return res
}

func TestBatchIsRejected(t *testing.T) {
	const (
		list = `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`
		call = `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"search_chats"}}`
		want = `{"error":"JSON-RPC batch requests are not supported: send one message per request"}`
	)
	// Почти 1 MiB — предел тела в handler-слое.
	large := "[" + strings.Repeat(list+",", 1<<20/(len(list)+1)-1) + list + "]"
	for _, tc := range []struct{ name, version, body string }{
		{"no version", "", "[" + list + "," + call + "]"},
		{"2025-03-26", "2025-03-26", "[" + list + "," + call + "]"},
		{"2025-06-18", "2025-06-18", "[" + list + "," + call + "]"},
		{"leading whitespace", "", " \t\r\n[" + call + "]"},
		{"one message", "", "[" + call + "]"},
		{"empty", "", "[]"},
		{"unfinished", "", "[" + call},
		{"large", "", large},
	} {
		t.Run(tc.name, func(t *testing.T) {
			catalog := &fakeCatalog{}
			res := servePOST(t, catalog, strings.NewReader(tc.body), tc.version)
			if res.Code != http.StatusBadRequest || res.Body.String() != want || res.Header().Get("Content-Type") != "application/json; charset=utf-8" {
				t.Errorf("status %d, headers %v, body %.200s", res.Code, res.Header(), res.Body)
			}
			if lists, calls := catalog.counts(); lists+calls != 0 {
				t.Errorf("catalog was used: %d lists, %d calls", lists, calls)
			}
		})
	}
}

func TestSingleMessageIsNotTakenForBatch(t *testing.T) {
	catalog := &fakeCatalog{}
	body := " \r\n" + `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"search_chats","arguments":{"query":"[1]"}}}`
	res := servePOST(t, catalog, strings.NewReader(body), "")
	if res.Code != http.StatusOK || len(catalog.calls) != 1 || catalog.calls[0].args != `{"query":"[1]"}` {
		t.Errorf("status %d, body %s, calls %+v", res.Code, res.Body, catalog.calls)
	}
}

func TestBodyReadErrors(t *testing.T) {
	const message = `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`
	limited := func(limit int) io.Reader {
		return http.MaxBytesReader(nil, io.NopCloser(strings.NewReader(message)), int64(limit))
	}
	for _, tc := range []struct {
		name   string
		body   io.Reader
		status int
		want   string
	}{
		{"over the limit", limited(len(message) - 1), http.StatusRequestEntityTooLarge, `{"error":"request body too large"}`},
		{"broken connection", io.MultiReader(strings.NewReader(message), iotest.ErrReader(errors.New("СЕКРЕТ"))), http.StatusBadRequest, `{"error":"failed to read request body"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			catalog := &fakeCatalog{}
			res := servePOST(t, catalog, tc.body, "")
			if res.Code != tc.status || res.Body.String() != tc.want {
				t.Errorf("status %d, body %s", res.Code, res.Body)
			}
			if lists, calls := catalog.counts(); lists+calls != 0 {
				t.Errorf("catalog was used: %d lists, %d calls", lists, calls)
			}
		})
	}
	if res := servePOST(t, &fakeCatalog{}, limited(len(message)), ""); res.Code != http.StatusOK {
		t.Errorf("body at the limit: status %d, body %s", res.Code, res.Body)
	}
}

func TestGetIsNotAllowed(t *testing.T) {
	srv := newServer(t, &fakeCatalog{}, 0, as(ownerClaims(1)))
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Accept", "text/event-stream")
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusMethodNotAllowed || resp.Header.Get("Allow") != http.MethodPost {
		t.Errorf("status %d, Allow %q", resp.StatusCode, resp.Header.Get("Allow"))
	}
}
