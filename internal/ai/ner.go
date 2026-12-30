package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/kraconst/GO_server/internal/domain"
)

// Entity identifies a PERSON, ORG or LOCATION by UTF-8 byte range [Start, End).
type Entity struct {
	Start, End int
	Kind       string
}

// Recognizer returns one ordered, non-overlapping list for each input field.
type Recognizer interface {
	Recognize(context.Context, []string) ([][]Entity, error)
}

// Slovnet sends unmasked text only to the local recognition service.
type Slovnet struct {
	endpoint string
	timeout  time.Duration
	client   *http.Client
}

// Keep batch limits in sync with the service. Never truncate a field: doing
// so could leave sensitive content in a suffix that is sent to the AI.
const (
	nerMaxFields   = 512
	nerMaxBytes    = 256 << 10
	nerMaxResponse = 4 << 20
)

var errNER = fmt.Errorf("%w: ai: local entity recognition failed", domain.ErrUnavailable)

func NewSlovnet(baseURL string, timeout time.Duration) (*Slovnet, error) {
	invalid := errors.New("ai: invalid local Slovnet endpoint or timeout")
	u, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil || timeout <= 0 || u.Scheme != "http" || u.User != nil ||
		u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Port() == "" ||
		(u.Path != "" && u.Path != "/") {
		return nil, invalid
	}
	switch u.Hostname() {
	case "slovnet":
		if u.Port() != "8091" {
			return nil, invalid
		}
	case "localhost":
		u.Host = "127.0.0.1:" + u.Port()
	default:
		addr, err := netip.ParseAddr(u.Hostname())
		if err != nil || !addr.IsLoopback() || addr.Zone() != "" {
			return nil, invalid
		}
	}
	return &Slovnet{
		endpoint: "http://" + u.Host + "/recognize",
		timeout:  timeout,
		client: &http.Client{
			// No environment proxy, no redirects and no compressed responses.
			Transport:     &http.Transport{DisableCompression: true, IdleConnTimeout: 30 * time.Second},
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}, nil
}

// CheckSummaryReady checks the local service without sending any chat data.
func (s *Slovnet) CheckSummaryReady(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	endpoint := strings.TrimSuffix(s.endpoint, "/recognize") + "/health"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return errNER
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return withInterruptCause(classifyTransportError(ctx, err))
	}
	defer resp.Body.Close()
	if code := resp.StatusCode; code == http.StatusTooManyRequests || (code >= 500 && code <= 599) {
		return statusError(resp, time.Now())
	}
	if resp.StatusCode != http.StatusOK {
		return errNER
	}
	return nil
}

func (s *Slovnet) Recognize(ctx context.Context, texts []string) ([][]Entity, error) {
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	result := make([][]Entity, 0, len(texts))
	for len(texts) > 0 {
		n, size := 0, 0
		for n < len(texts) && n < nerMaxFields && len(texts[n]) <= nerMaxBytes-size {
			if !utf8.ValidString(texts[n]) {
				return nil, errNER
			}
			size += len(texts[n])
			n++
		}
		if n == 0 {
			return nil, errNER
		}
		batch, err := s.batch(ctx, texts[:n])
		if ctx.Err() != nil {
			return nil, fmt.Errorf("%w: %w", errNER, ctx.Err())
		}
		if err != nil {
			return nil, err
		}
		result = append(result, batch...)
		texts = texts[n:]
	}
	return result, nil
}

func (s *Slovnet) batch(ctx context.Context, texts []string) ([][]Entity, error) {
	body, err := json.Marshal(struct {
		Texts []string `json:"texts"`
	}{texts})
	if err != nil {
		return nil, errNER
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, errNER
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, classifyTransportError(ctx, err)
	}
	defer resp.Body.Close()
	if code := resp.StatusCode; code == http.StatusTooManyRequests || (code >= 500 && code <= 599) {
		return nil, statusError(resp, time.Now())
	}
	if resp.StatusCode != http.StatusOK {
		return nil, errNER
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, nerMaxResponse+1))
	if err != nil || len(data) > nerMaxResponse {
		return nil, errNER
	}
	var payload struct {
		Entities [][]struct {
			Start *int   `json:"start"` // zero is valid, missing or null is not
			End   int    `json:"end"`
			Kind  string `json:"kind"`
		} `json:"entities"`
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if d.Decode(&payload) != nil || d.Decode(new(any)) != io.EOF || len(payload.Entities) != len(texts) {
		return nil, errNER
	}
	result := make([][]Entity, len(texts))
	for i, entities := range payload.Entities {
		if entities == nil {
			return nil, errNER
		}
		last := 0
		text := texts[i]
		for _, e := range entities {
			if e.Start == nil || *e.Start < last || e.End <= *e.Start || e.End > len(text) ||
				!utf8.RuneStart(text[*e.Start]) || (e.End < len(text) && !utf8.RuneStart(text[e.End])) ||
				(e.Kind != "PERSON" && e.Kind != "ORG" && e.Kind != "LOCATION") {
				return nil, errNER
			}
			result[i] = append(result[i], Entity{Start: *e.Start, End: e.End, Kind: e.Kind})
			last = e.End
		}
	}
	return result, nil
}
