package usecase_test

import (
	"context"
	"testing"

	"github.com/kraconst/GO_server/internal/usecase"
)

type canceledDepthQueue struct {
	usecase.SummaryQueueRepository
}

func (*canceledDepthQueue) SummaryQueueDepth(ctx context.Context) (int, error) {
	return 0, ctx.Err()
}

func TestQueueLenContextCanceled(t *testing.T) {
	uc := usecase.NewChatSummaryUsecase(nil, nil, nil)
	uc.SetSummaryQueue(&canceledDepthQueue{}, 0)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if got := uc.QueueLenContext(ctx); got != -1 {
		t.Fatalf("canceled queue depth = %d, want unavailable", got)
	}
	if got := uc.QueueLen(); got != 0 {
		t.Fatalf("fresh queue depth = %d, want empty", got)
	}
}

func TestChatSummaryUsecase_QueueLen(t *testing.T) {
	t.Run("counts jobs waiting in the queue", func(t *testing.T) {
		uc := newGenEnv().uc(50)
		// Воркер Run не запущен: задачи остаются в очереди.
		uc.Enqueue(context.Background(), genCompanyID, 101)
		uc.Enqueue(context.Background(), genCompanyID, 102)
		uc.Enqueue(context.Background(), genCompanyID, 103)

		if got := uc.QueueLen(); got != 3 {
			t.Fatalf("expected 3 queued jobs, got %d", got)
		}
	})

	t.Run("duplicate chat is queued once", func(t *testing.T) {
		uc := newGenEnv().uc(50)
		uc.Enqueue(context.Background(), genCompanyID, 101)
		uc.Enqueue(context.Background(), genCompanyID, 101)

		if got := uc.QueueLen(); got != 1 {
			t.Fatalf("expected 1 queued job after a duplicate enqueue, got %d", got)
		}
	})

	t.Run("zero without AI", func(t *testing.T) {
		env := newGenEnv()
		uc := usecase.NewChatSummaryUsecase(env.summaries, env.chats, env.accounts)
		uc.Enqueue(context.Background(), genCompanyID, 101)

		if got := uc.QueueLen(); got != 0 {
			t.Fatalf("expected 0 queued jobs when AI is disabled, got %d", got)
		}
	})
}
