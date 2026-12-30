package main

import (
	"context"
	"testing"
	"time"

	"github.com/kraconst/GO_server/internal/config"
	"github.com/kraconst/GO_server/internal/usecase"
)

type summaryQueueStub struct {
	usecase.SummaryQueueRepository
	enabled bool
}

func (s *summaryQueueStub) EnableSummaryQueue()                          { s.enabled = true }
func (*summaryQueueStub) SummaryQueueDepth(context.Context) (int, error) { return 7, nil }

func TestConfigureSummaryQueue(t *testing.T) {
	for _, tc := range []struct {
		name, key, model string
		wantEnabled      bool
	}{
		{"no key", "", "summary", false},
		{"no model", "test", " ", false},
		{"configured", "test", "summary", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			summarizer, err := newSummarizer(config.AIConfig{
				APIKey: tc.key, Model: tc.model, Timeout: time.Second, MaxChars: 1000,
			}, nil)
			if err != nil {
				t.Fatal(err)
			}
			summaries := usecase.NewChatSummaryUsecaseWithAI(nil, nil, nil, nil, summarizer, nil, 0)
			queue := &summaryQueueStub{}
			configureSummaryQueue(summaries, queue, queue, summarizer, time.Second+requestReserve)
			if queue.enabled != tc.wantEnabled {
				t.Errorf("enqueue enabled = %t, want %t", queue.enabled, tc.wantEnabled)
			}
			if got := summaries.QueueLen(); got != 7 {
				t.Errorf("queue depth = %d, want 7", got)
			}
		})
	}
}
