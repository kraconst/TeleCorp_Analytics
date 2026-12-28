package ai

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kraconst/GO_server/internal/domain"
)

func testSlovnet(t *testing.T, timeout time.Duration, handler http.HandlerFunc) *Slovnet {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	client, err := NewSlovnet(server.URL+"/", timeout)
	if err != nil {
		t.Fatal(err)
	}
	return client
}

func TestSlovnetLocalOnly(t *testing.T) {
	for _, endpoint := range []string{"http://slovnet:8091", "http://[::1]:8091", "http://localhost:8091"} {
		if _, err := NewSlovnet(endpoint, time.Second); err != nil {
			t.Fatal(err)
		}
	}
	for _, endpoint := range []string{"https://example.org", "http://slovnet.example.org:8091", "http://10.0.0.1:8091",
		"http://localhost:8091/?q=secret", "http://secret@127.0.0.1:8091", "http://localhost:8091/secret"} {
		if _, err := NewSlovnet(endpoint, time.Second); err == nil || strings.Contains(err.Error(), "secret") {
			t.Error("invalid endpoint accepted or exposed")
		}
	}
	if _, err := NewSlovnet("http://localhost:8091", 0); err == nil {
		t.Error("invalid timeout accepted")
	}
}

func TestSlovnetUTF8(t *testing.T) {
	texts := []string{"🌐Анна", "", "ABC Омск"}
	client := testSlovnet(t, time.Second, func(w http.ResponseWriter, r *http.Request) {
		var input struct{ Texts []string }
		if r.Method != "POST" || r.URL.Path != "/recognize" || r.Header.Get("Content-Type") != "application/json" ||
			json.NewDecoder(r.Body).Decode(&input) != nil || !reflect.DeepEqual(input.Texts, texts) {
			t.Error("unexpected recognition request")
		}
		io.WriteString(w, `{"entities":[[{"start":4,"end":12,"kind":"PERSON"}],[],[{"start":0,"end":3,"kind":"ORG"},{"start":4,"end":12,"kind":"LOCATION"}]]}`)
	})
	got, err := client.Recognize(t.Context(), texts)
	want := [][]Entity{{{4, 12, "PERSON"}}, nil, {{0, 3, "ORG"}, {4, 12, "LOCATION"}}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("entities %v, error %v", got, err)
	}
}

func TestSlovnetFailClosed(t *testing.T) {
	for name, response := range map[string]string{
		"empty":          "",
		"missing":        `{"entities":[]}`,
		"null":           `{"entities":[null]}`,
		"extra":          `{"entities":[[],[]]}`,
		"trailing":       `{"entities":[[]]} {}`,
		"unknown field":  `{"entities":[[]],"error":"secret"}`,
		"missing start":  `{"entities":[[{"end":4,"kind":"PERSON"}]]}`,
		"unknown type":   `{"entities":[[{"start":0,"end":4,"kind":"secret"}]]}`,
		"negative":       `{"entities":[[{"start":-1,"end":4,"kind":"PERSON"}]]}`,
		"past end":       `{"entities":[[{"start":0,"end":13,"kind":"PERSON"}]]}`,
		"empty span":     `{"entities":[[{"start":4,"end":4,"kind":"PERSON"}]]}`,
		"split emoji":    `{"entities":[[{"start":1,"end":4,"kind":"PERSON"}]]}`,
		"split Cyrillic": `{"entities":[[{"start":4,"end":5,"kind":"PERSON"}]]}`,
		"overlap":        `{"entities":[[{"start":0,"end":6,"kind":"ORG"},{"start":4,"end":12,"kind":"PERSON"}]]}`,
		"oversize":       `{"entities":[[]]}` + strings.Repeat(" ", nerMaxResponse),
		"429":            "secret",
		"redirect":       "secret",
	} {
		t.Run(name, func(t *testing.T) {
			var calls atomic.Int32
			client := testSlovnet(t, 2*time.Second, func(w http.ResponseWriter, r *http.Request) {
				if calls.Add(1) > 1 {
					t.Error("unexpected redirect or retry")
					return
				}
				switch name {
				case "429":
					w.WriteHeader(http.StatusTooManyRequests)
				case "redirect":
					w.Header().Set("Location", "/secret")
					w.WriteHeader(http.StatusTemporaryRedirect)
				}
				io.WriteString(w, response)
			})
			got, err := client.Recognize(t.Context(), []string{"🌐Анна"})
			if got != nil || !errors.Is(err, domain.ErrUnavailable) || strings.Contains(err.Error(), "secret") {
				t.Fatal("bad response accepted or exposed")
			}
		})
	}
}

func TestSlovnetBatchAllOrNothing(t *testing.T) {
	var calls atomic.Int32
	client := testSlovnet(t, time.Second, func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) == 1 {
			json.NewEncoder(w).Encode(map[string]any{"entities": make([][0]Entity, nerMaxFields)})
			return
		}
		w.WriteHeader(http.StatusServiceUnavailable)
	})
	for _, texts := range [][]string{{"\xff"}, {strings.Repeat("x", nerMaxBytes+1)}, make([]string, nerMaxFields+1)} {
		if result, err := client.Recognize(t.Context(), texts); result != nil || !errors.Is(err, domain.ErrUnavailable) {
			t.Fatal("partial result accepted")
		}
	}
	if calls.Load() != 2 {
		t.Fatalf("got %d requests", calls.Load())
	}
}

func TestSlovnetCancellation(t *testing.T) {
	client := testSlovnet(t, 20*time.Millisecond, func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(80 * time.Millisecond)
		io.WriteString(w, `{"entities":[[]]}`)
	})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for c, want := range map[context.Context]error{ctx: context.Canceled, t.Context(): context.DeadlineExceeded} {
		_, err := client.Recognize(c, []string{"secret"})
		if !errors.Is(err, domain.ErrUnavailable) || !errors.Is(err, want) {
			t.Fatalf("expected %v, got %v", want, err)
		}
	}
}
