package sim

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/kraconst/GO_server/internal/domain"
)

const (
	llmHistoryLimit  = 20
	llmResponseLimit = 1 << 20
)

// LLMGenerator generates manager replies with an OpenAI-compatible provider.
type LLMGenerator struct {
	endpoint string
	apiKey   string
	model    string
	client   *http.Client
}

func NewLLMGenerator(baseURL, apiKey, model string, timeout time.Duration) (*LLMGenerator, error) {
	apiKey = strings.TrimSpace(apiKey)
	model = strings.TrimSpace(model)
	if apiKey == "" {
		return nil, errors.New("LLM manager: AI_API_KEY is required")
	}
	if model == "" {
		return nil, errors.New("LLM manager: AI_MODEL or --llm-model is required")
	}
	if timeout <= 0 {
		return nil, errors.New("LLM manager: request timeout must be positive")
	}
	base, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil || base.Hostname() == "" || (base.Scheme != "http" && base.Scheme != "https") ||
		base.User != nil || base.ForceQuery || base.RawQuery != "" || base.Fragment != "" {
		return nil, errors.New("LLM manager: invalid AI_API_BASE_URL")
	}
	return &LLMGenerator{
		endpoint: strings.TrimRight(base.String(), "/") + "/chat/completions",
		apiKey:   apiKey,
		model:    model,
		client: &http.Client{
			Timeout: timeout,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}, nil
}

type llmMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// Reply uses the latest messages of a single dialogue, in chronological order.
func (g *LLMGenerator) Reply(ctx context.Context, systemPrompt string, history []domain.Message) (string, error) {
	if len(history) == 0 || history[len(history)-1].Direction != domain.MessageDirectionIn {
		return "", errors.New("LLM manager: history must end with a client message")
	}
	if len(history) > llmHistoryLimit {
		history = history[len(history)-llmHistoryLimit:]
	}
	messages := make([]llmMessage, 1, len(history)+1)
	messages[0] = llmMessage{Role: "system", Content: systemPrompt}
	for _, message := range history {
		switch message.Direction {
		case domain.MessageDirectionIn:
			messages = append(messages, llmMessage{Role: "user", Content: message.Text})
		case domain.MessageDirectionOut:
			messages = append(messages, llmMessage{Role: "assistant", Content: message.Text})
		default:
			return "", errors.New("LLM manager: invalid message direction")
		}
	}
	payload, err := json.Marshal(struct {
		Model    string       `json:"model"`
		Messages []llmMessage `json:"messages"`
	}{Model: g.model, Messages: messages})
	if err != nil {
		return "", errors.New("LLM manager: could not encode request")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, g.endpoint, bytes.NewReader(payload))
	if err != nil {
		return "", errors.New("LLM manager: could not build request")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+g.apiKey)
	resp, err := g.client.Do(req)
	if err != nil {
		return "", llmTransportError(ctx, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("LLM manager: provider returned HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, llmResponseLimit+1))
	if err != nil {
		return "", llmTransportError(ctx, err)
	}
	if len(body) > llmResponseLimit {
		return "", errors.New("LLM manager: provider response exceeds size limit")
	}
	var completion struct {
		Choices []struct {
			Message llmMessage `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(body, &completion); err != nil {
		return "", errors.New("LLM manager: invalid provider response")
	}
	if len(completion.Choices) == 0 {
		return "", errors.New("LLM manager: provider returned no replies")
	}
	reply := strings.TrimSpace(completion.Choices[0].Message.Content)
	if reply == "" {
		return "", errors.New("LLM manager: provider returned an empty reply")
	}
	return reply, nil
}

func llmTransportError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return fmt.Errorf("LLM manager request: %w", ctx.Err())
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("LLM manager request timed out: %w", context.DeadlineExceeded)
	}
	return errors.New("LLM manager: provider connection or response failed")
}
