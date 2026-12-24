package handler_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/handler"
	"github.com/kraconst/GO_server/internal/mcp"
	"github.com/kraconst/GO_server/internal/usecase"
	"github.com/kraconst/GO_server/internal/usecase/readtools"
)

const (
	mcpTestPath   = "/mcp"
	mcpTestOrigin = "https://mcp.example.test"
	mcpListTools  = `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`
)

// mcpServerStub запоминает запросы, прошедшие проверки handler-слоя.
type mcpServerStub struct {
	calls   int
	claims  domain.AuthClaims
	tokenID int64
	bodyErr error
}

func (s *mcpServerStub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.calls++
	s.claims, _ = domain.AuthClaimsFrom(r.Context())
	s.tokenID, _ = domain.APITokenIDFrom(r.Context())
	_, s.bodyErr = io.Copy(io.Discard, r.Body)
	w.WriteHeader(http.StatusAccepted)
}

type mcpAuthStub struct {
	err   error
	calls int
}

func (s *mcpAuthStub) Authenticate(context.Context, string) (domain.AuthClaims, int64, error) {
	s.calls++
	return domain.AuthClaims{UserID: 1, CompanyID: 1, Role: domain.RoleOwner}, 5, s.err
}

// mcpTestData — данные настоящего каталога инструментов.
type mcpTestData struct{}

func (mcpTestData) ListByFilter(ctx context.Context, f domain.ChatFilter) ([]domain.Chat, error) {
	if source, _ := domain.AccessSourceFrom(ctx); source != domain.AccessSourceMCP || f.CompanyID != authCompanyID {
		return nil, fmt.Errorf("unexpected scope: source %q, company %d", source, f.CompanyID)
	}
	return []domain.Chat{{ID: 101}}, nil
}

func (mcpTestData) GetDetails(_ context.Context, _, id int64) (*usecase.ChatDetails, error) {
	if id != 101 {
		return nil, domain.ErrNotFound
	}
	return &usecase.ChatDetails{Chat: domain.Chat{ID: id}, Contact: &domain.Contact{Name: "Анна"}}, nil
}

func (mcpTestData) GetDashboard(context.Context, int64, time.Time, time.Time) (*domain.DashboardStats, error) {
	return &domain.DashboardStats{MessagesIn: 42}, nil
}

func newRealMCPServer() http.Handler {
	data := mcpTestData{}
	return mcp.NewHandler(readtools.NewCatalog(readtools.Dependencies{Chats: data, Dashboard: data}),
		mcp.Options{Logger: slog.New(slog.DiscardHandler)})
}

func newMCPFixture(t *testing.T, server http.Handler, required bool, origins ...string) tokenHTTPFixture {
	t.Helper()
	return newTokenHTTPFixture(t, func(h *handler.Handler, tokens *usecase.APITokenUsecase) {
		h.SetMCP(server, tokens, origins)
		if !required {
			withoutRequiredAuth(t, h)
		}
	})
}

func mcpRequest(router http.Handler, method, body string, header http.Header) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, mcpTestPath, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	for name, values := range header {
		req.Header[name] = values
	}
	res := httptest.NewRecorder()
	router.ServeHTTP(res, req)
	return res
}

func authorization(values ...string) http.Header { return http.Header{"Authorization": values} }

func forEachAuthMode(t *testing.T, run func(t *testing.T, required bool)) {
	for _, required := range []bool{true, false} {
		t.Run(fmt.Sprintf("required=%v", required), func(t *testing.T) { run(t, required) })
	}
}

type bearerTransport string

func (b bearerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+string(b))
	return http.DefaultTransport.RoundTrip(r)
}

func connectMCP(t *testing.T, router http.Handler, secret string) *sdk.ClientSession {
	t.Helper()
	srv := httptest.NewServer(router)
	t.Cleanup(srv.Close)
	client := sdk.NewClient(&sdk.Implementation{Name: "test", Version: "1"}, nil)
	session, err := client.Connect(t.Context(), &sdk.StreamableClientTransport{
		Endpoint: srv.URL + mcpTestPath, HTTPClient: &http.Client{Transport: bearerTransport(secret)}, MaxRetries: -1,
	}, nil)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(func() { _ = session.Close() })
	return session
}

func TestMCPHTTPRealClient(t *testing.T) {
	forEachAuthMode(t, func(t *testing.T, required bool) {
		f := newMCPFixture(t, newRealMCPServer(), required)
		for _, tc := range []struct {
			name, bearer string
			tools        []string
			dashboard    string
			forbidden    bool
		}{
			{"owner", f.owner, []string{readtools.ToolSearchChats, readtools.ToolGetDashboardStats}, "42", false},
			{"manager", f.manager, []string{readtools.ToolSearchChats}, "forbidden", true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				session := connectMCP(t, f.router, f.issue(t, tc.bearer).Token)
				list, err := session.ListTools(t.Context(), nil)
				if err != nil {
					t.Fatal(err)
				}
				var names []string
				for _, tool := range list.Tools {
					names = append(names, tool.Name)
				}
				if !slices.Equal(names, tc.tools) {
					t.Fatalf("tools = %v, want %v", names, tc.tools)
				}
				for _, call := range []struct {
					tool, want string
					isError    bool
				}{
					{readtools.ToolSearchChats, "101", false},
					{readtools.ToolGetDashboardStats, tc.dashboard, tc.forbidden},
				} {
					result, err := session.CallTool(t.Context(), &sdk.CallToolParams{Name: call.tool})
					if err != nil {
						t.Fatal(err)
					}
					if len(result.Content) != 1 {
						t.Fatalf("%s: %d content items, want 1", call.tool, len(result.Content))
					}
					text, ok := result.Content[0].(*sdk.TextContent)
					if !ok || result.IsError != call.isError || !strings.Contains(text.Text, call.want) {
						t.Fatalf("%s: isError=%v content=%+v, want %q", call.tool, result.IsError, result.Content[0], call.want)
					}
				}
			})
		}
	})
}

// Ошибка инструмента — это HTTP 200 с isError, а не HTTP-ошибка.
func TestMCPHTTPToolErrorIsOK(t *testing.T) {
	f := newMCPFixture(t, newRealMCPServer(), true)
	res := mcpRequest(f.router, http.MethodPost,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"`+readtools.ToolGetDashboardStats+`"}}`,
		authorization("Bearer "+f.issue(t, f.manager).Token))
	assertAuthStatus(t, res, http.StatusOK)
	body := decodeAuthResponse[struct {
		Result struct {
			IsError bool `json:"isError"`
		} `json:"result"`
	}](t, res)
	if !body.Result.IsError {
		t.Fatalf("response = %s, want isError", res.Body)
	}
}

// Права проверяются на каждом запросе: уже подключённый клиент теряет доступ сразу.
func TestMCPHTTPAccessLostBetweenRequests(t *testing.T) {
	for _, tc := range []struct {
		name string
		lose func(t *testing.T, f tokenHTTPFixture, tokenID int64)
	}{
		{"revoked", func(t *testing.T, f tokenHTTPFixture, tokenID int64) {
			res := f.request(http.MethodDelete, fmt.Sprintf("%s/%d", tokensPath, tokenID), "", f.owner)
			assertAuthStatus(t, res, http.StatusNoContent)
		}},
		{"employee deactivated", func(_ *testing.T, f tokenHTTPFixture, _ int64) {
			f.repo.update(func() { f.repo.users[tokenManagerID].active = false })
		}},
		{"user deleted", func(_ *testing.T, f tokenHTTPFixture, _ int64) {
			f.repo.update(func() { delete(f.repo.users, tokenManagerID) })
		}},
		{"moved to another company", func(_ *testing.T, f tokenHTTPFixture, _ int64) {
			f.repo.update(func() { f.repo.users[tokenManagerID].companyID = 99 })
		}},
		{"expired", func(_ *testing.T, f tokenHTTPFixture, tokenID int64) {
			f.repo.update(func() { f.repo.tokens[tokenID-1].ExpiresAt = time.Now().Add(-time.Second) })
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newMCPFixture(t, newRealMCPServer(), true)
			token := f.issue(t, f.manager)
			session := connectMCP(t, f.router, token.Token)
			if _, err := session.ListTools(t.Context(), nil); err != nil {
				t.Fatal(err)
			}
			tc.lose(t, f, token.ID)
			if _, err := session.ListTools(t.Context(), nil); err == nil {
				t.Fatal("connected client kept access")
			}
			assertChallenge(t, mcpRequest(f.router, http.MethodPost, mcpListTools, authorization("Bearer "+token.Token)))
		})
	}
}

func TestMCPHTTPRejectsInvalidCredentials(t *testing.T) {
	forEachAuthMode(t, func(t *testing.T, required bool) {
		stub := &mcpServerStub{}
		f := newMCPFixture(t, stub, required)
		secret := f.issue(t, f.owner).Token
		for name, header := range map[string]http.Header{
			"no header":     nil,
			"owner JWT":     authorization(f.owner),
			"manager JWT":   authorization(f.manager),
			"unknown token": authorization("Bearer tca_" + strings.Repeat("A", 43)),
			"garbage":       authorization("Bearer garbage"),
			"no scheme":     authorization(secret),
			"basic scheme":  authorization("Basic " + secret),
			"empty bearer":  authorization("Bearer "),
			"extra field":   authorization("Bearer " + secret + " x"),
			"two headers":   authorization("Bearer "+secret, "Bearer "+secret),
			"token and JWT": authorization("Bearer "+secret, f.owner),
		} {
			t.Run(name, func(t *testing.T) {
				for _, method := range []string{http.MethodPost, http.MethodGet} {
					assertChallenge(t, mcpRequest(f.router, method, mcpListTools, header))
				}
			})
		}
		if stub.calls != 0 {
			t.Fatalf("rejected requests reached the MCP server %d times", stub.calls)
		}
	})
}

func TestAPITokenIsRejectedByREST(t *testing.T) {
	forEachAuthMode(t, func(t *testing.T, required bool) {
		f := newMCPFixture(t, &mcpServerStub{}, required)
		bearer := "Bearer " + f.issue(t, f.owner).Token
		for _, path := range []string{"/me", "/chats", "/accounts", "/analytics/dashboard", tokensPath, "/mcp/", "/mcp/x"} {
			assertChallenge(t, f.request(http.MethodGet, path, "", bearer))
		}
	})
}

// Обход JWT действует только для точного пути /mcp.
func TestMCPBypassIsExact(t *testing.T) {
	stub := &mcpServerStub{}
	f := newMCPFixture(t, stub, true)
	for _, path := range []string{"/mcp/", "/mcp/x", "/mcpx", "/MCP", "/chats?x=/mcp"} {
		assertChallenge(t, f.request(http.MethodPost, path, mcpListTools))
	}
	if stub.calls != 0 {
		t.Fatal("request reached the MCP server by a different path")
	}
}

func TestMCPHTTPOrigin(t *testing.T) {
	for _, tc := range []struct {
		name    string
		allowed []string
		origin  []string
		ok      bool
	}{
		{"no header", []string{mcpTestOrigin}, nil, true},
		{"no header, empty list", nil, nil, true},
		{"allowed", []string{"https://other.example.test", mcpTestOrigin}, []string{mcpTestOrigin}, true},
		{"foreign", []string{mcpTestOrigin}, []string{"https://evil.example.test"}, false},
		{"empty list", nil, []string{mcpTestOrigin}, false},
		{"null", []string{mcpTestOrigin}, []string{"null"}, false},
		{"empty value", []string{mcpTestOrigin, ""}, []string{""}, false},
		{"other scheme", []string{mcpTestOrigin}, []string{"http://mcp.example.test"}, false},
		{"other port", []string{mcpTestOrigin}, []string{mcpTestOrigin + ":8443"}, false},
		{"suffix", []string{mcpTestOrigin}, []string{mcpTestOrigin + ".evil.test"}, false},
		{"several headers", []string{mcpTestOrigin}, []string{mcpTestOrigin, mcpTestOrigin}, false},
		{"wildcard is not supported", []string{"*"}, []string{mcpTestOrigin}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server, auth := &mcpServerStub{}, &mcpAuthStub{}
			h := newMockHandler()
			h.SetMCP(server, auth, tc.allowed)
			header := authorization("Bearer token")
			if tc.origin != nil {
				header["Origin"] = tc.origin
			}
			res := mcpRequest(newObsEnv(h).router, http.MethodPost, mcpListTools, header)
			if tc.ok {
				assertAuthStatus(t, res, http.StatusAccepted)
				return
			}
			assertAuthStatus(t, res, http.StatusForbidden)
			if msg := assertErrorBody(t, res); msg != "origin is not allowed" {
				t.Fatalf("error = %q", msg)
			}
			if auth.calls != 0 || server.calls != 0 {
				t.Fatalf("foreign origin reached authentication (%d) or the server (%d)", auth.calls, server.calls)
			}
		})
	}
}

func TestMCPHTTPDisabled(t *testing.T) {
	tokens := usecase.NewAPITokenUsecase(newTokenRepoFake(), usecase.APITokenOptions{})
	for name, install := range map[string]func(*handler.Handler){
		"never installed":         func(*handler.Handler) {},
		"nil server":              func(h *handler.Handler) { h.SetMCP(nil, tokens, nil) },
		"typed nil server":        func(h *handler.Handler) { h.SetMCP((*mcpServerStub)(nil), tokens, nil) },
		"nil func server":         func(h *handler.Handler) { h.SetMCP(http.HandlerFunc(nil), tokens, nil) },
		"nil authenticator":       func(h *handler.Handler) { h.SetMCP(&mcpServerStub{}, nil, nil) },
		"typed nil authenticator": func(h *handler.Handler) { h.SetMCP(&mcpServerStub{}, (*usecase.APITokenUsecase)(nil), nil) },
		"removed": func(h *handler.Handler) {
			h.SetMCP(&mcpServerStub{}, tokens, nil)
			h.SetMCP(nil, nil, nil)
		},
	} {
		t.Run(name, func(t *testing.T) {
			forEachAuthMode(t, func(t *testing.T, required bool) {
				f := newSearchHTTPFixture(t, func(h *handler.Handler) {
					install(h)
					if !required {
						withoutRequiredAuth(t, h)
					}
				})
				for _, header := range []http.Header{nil, authorization(f.owner)} {
					for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodDelete} {
						res := mcpRequest(f.router, method, "", header)
						assertAuthStatus(t, res, http.StatusNotFound)
						if msg := assertErrorBody(t, res); msg != "MCP is disabled" {
							t.Fatalf("error = %q", msg)
						}
					}
				}
			})
		})
	}
}

func TestMCPHTTPMethods(t *testing.T) {
	f := newMCPFixture(t, newRealMCPServer(), true)
	header := authorization("bearer " + f.issue(t, f.owner).Token)
	assertAuthStatus(t, mcpRequest(f.router, http.MethodPost, mcpListTools, header), http.StatusOK)
	assertAuthStatus(t, mcpRequest(f.router, http.MethodPost, `{"jsonrpc":"2.0","method":"notifications/initialized"}`, header), http.StatusAccepted)
	for _, method := range []string{http.MethodGet, http.MethodPut, http.MethodPatch} {
		res := mcpRequest(f.router, method, "", header)
		assertAuthStatus(t, res, http.StatusMethodNotAllowed)
		if res.Header().Get("Allow") != http.MethodPost {
			t.Fatalf("%s: Allow = %q", method, res.Header().Get("Allow"))
		}
	}
	res := mcpRequest(f.router, http.MethodPost, `{"jsonrpc":"2.0","id":1,"method":"`+strings.Repeat("a", 1<<20)+`"}`, header)
	assertMCPJSONError(t, res, http.StatusRequestEntityTooLarge, "request body too large")
	header.Set("Content-Type", "text/plain")
	assertAuthStatus(t, mcpRequest(f.router, http.MethodPost, mcpListTools, header), http.StatusUnsupportedMediaType)
}

func TestMCPHTTPRejectsBatch(t *testing.T) {
	f := newMCPFixture(t, newRealMCPServer(), true)
	batch := "[" + mcpListTools + "]"
	assertChallenge(t, mcpRequest(f.router, http.MethodPost, batch, nil))
	res := mcpRequest(f.router, http.MethodPost, batch, authorization("Bearer "+f.issue(t, f.owner).Token))
	assertMCPJSONError(t, res, http.StatusBadRequest, "JSON-RPC batch requests are not supported: send one message per request")
}

func assertMCPJSONError(t *testing.T, res *httptest.ResponseRecorder, status int, want string) {
	t.Helper()
	assertAuthStatus(t, res, status)
	if got := res.Header().Get("Content-Type"); got != "application/json; charset=utf-8" {
		t.Fatalf("Content-Type = %q", got)
	}
	if msg := assertErrorBody(t, res); msg != want {
		t.Fatalf("error = %q, want %q", msg, want)
	}
}

func TestMCPHTTPAuthenticatorFailure(t *testing.T) {
	for _, tc := range []struct {
		name   string
		err    error
		status int
		msg    string
	}{
		{"database", errors.New("dial db: " + secretMarker), http.StatusInternalServerError, "internal server error"},
		// Сбой БД, завёрнутый в доменную ошибку, не должен стать ответом 4xx с деталями.
		{"domain error", fmt.Errorf("%w: %s", domain.ErrValidation, secretMarker), http.StatusInternalServerError, "internal server error"},
		{"unavailable", fmt.Errorf("%w: %s", domain.ErrUnavailable, secretMarker), http.StatusServiceUnavailable, "service unavailable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := &mcpServerStub{}
			h := newMockHandler()
			h.SetMCP(server, &mcpAuthStub{err: tc.err}, nil)
			env := newObsEnv(h)
			res := mcpRequest(env.router, http.MethodPost, mcpListTools, authorization("Bearer token"))
			requireStatus(t, res, tc.status)
			if msg := assertErrorBody(t, res); msg != tc.msg || server.calls != 0 {
				t.Fatalf("error = %q, server calls = %d", msg, server.calls)
			}
			requireLogField(t, env.findLogRecord(t, "http request"), "error", tc.err.Error())
		})
	}
}

// Права и ID токена видны и MCP-серверу, и остальному handler-коду; лимит тела сохраняется.
func TestServeMCPPassesIdentity(t *testing.T) {
	server := &mcpServerStub{}
	h := newMockHandler()
	h.SetMCP(server, &mcpAuthStub{}, nil)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, mcpTestPath, strings.NewReader("{}"))
	c.Request.Header.Set("Authorization", "Bearer token")
	h.ServeMCP(c)
	want := domain.AuthClaims{UserID: 1, CompanyID: 1, Role: domain.RoleOwner}
	if claims, ok := handler.AuthClaimsFromGin(c); !ok || claims != want {
		t.Fatalf("gin claims = %+v, %v", claims, ok)
	}
	if id, _ := domain.APITokenIDFrom(c.Request.Context()); server.claims != want || server.tokenID != 5 || id != 5 {
		t.Fatalf("server got claims %+v, token %d; request token %d", server.claims, server.tokenID, id)
	}

	res := mcpRequest(h.InitRoutes(), http.MethodPost, strings.Repeat("a", 1<<20+1), authorization("Bearer token"))
	assertAuthStatus(t, res, http.StatusAccepted)
	var tooLarge *http.MaxBytesError
	if !errors.As(server.bodyErr, &tooLarge) {
		t.Fatalf("body error = %v, want the 1 MiB limit", server.bodyErr)
	}
}

func TestAPITokenSecretIsNotObservable(t *testing.T) {
	f := newMCPFixture(t, newRealMCPServer(), true, mcpTestOrigin)
	token := f.issue(t, f.owner)
	header := authorization("Bearer " + token.Token)
	foreign := header.Clone()
	foreign.Set("Origin", "https://evil.example.test")

	responses := []*httptest.ResponseRecorder{
		mcpRequest(f.router, http.MethodPost, mcpListTools, header),
		mcpRequest(f.router, http.MethodGet, "", header),
		mcpRequest(f.router, http.MethodPost, "broken", header),
		mcpRequest(f.router, http.MethodPost, mcpListTools, foreign),
		f.request(http.MethodGet, "/me", "", "Bearer "+token.Token),
		f.request(http.MethodGet, tokensPath, "", f.owner),
	}
	f.repo.err = errors.New("db is down")
	responses = append(responses, mcpRequest(f.router, http.MethodPost, mcpListTools, header))
	f.repo.err = nil
	assertAuthStatus(t, f.request(http.MethodDelete, tokensPath+"/1", "", f.owner), http.StatusNoContent)
	responses = append(responses, mcpRequest(f.router, http.MethodPost, mcpListTools, header))

	wantStatuses := []int{200, 405, 400, 403, 401, 200, 500, 401}
	outputs := []string{f.logs.String(), f.request(http.MethodGet, "/metrics", "").Body.String()}
	for i, res := range responses {
		assertAuthStatus(t, res, wantStatuses[i])
		raw, err := json.Marshal(res.Header())
		if err != nil {
			t.Fatal(err)
		}
		outputs = append(outputs, res.Body.String()+string(raw))
	}
	if !strings.Contains(outputs[0], `"route":"/mcp"`) || !strings.Contains(outputs[1], `route="/mcp"`) {
		t.Fatal("/mcp requests are missing in the log or metrics")
	}
	sum := sha256.Sum256([]byte(token.Token))
	for i, output := range outputs {
		if strings.Contains(output, strings.TrimPrefix(token.Token, "tca_")) || strings.Contains(output, hex.EncodeToString(sum[:])) {
			t.Fatalf("output %d exposes the token or its hash", i)
		}
	}
}
