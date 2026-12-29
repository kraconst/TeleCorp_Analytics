package usecase_test

import (
	"context"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/usecase"
)

// While Run is active, inspect progress through counts.
type workerQueue struct {
	mu       sync.Mutex
	jobs     []domain.SummaryJob
	claims   int
	renewals int
	renewErr error
	finished []domain.SummaryOutcome
	delay    time.Duration
}

func (q *workerQueue) counts() (renewals, finished int) {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.renewals, len(q.finished)
}

func (q *workerQueue) EnqueueSummary(_ context.Context, companyID, chatID int64) error {
	q.jobs = append(q.jobs, domain.SummaryJob{CompanyID: companyID, ChatID: chatID, LeaseID: 8, Revision: 3})
	return nil
}

func (q *workerQueue) SummaryQueueDepth(context.Context) (int, error) {
	return len(q.jobs), nil
}

func (q *workerQueue) ClaimSummary(_ context.Context, lease time.Duration) (*domain.SummaryJob, error) {
	q.claims++
	if len(q.jobs) == 0 || lease != 30*time.Second {
		return nil, nil
	}
	job := q.jobs[0]
	q.jobs = q.jobs[1:]
	return &job, nil
}

func (q *workerQueue) RenewSummary(_ context.Context, job domain.SummaryJob, lease time.Duration) error {
	if job.LeaseID != 8 || lease != 30*time.Second {
		return domain.ErrConflict
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	q.renewals++
	return q.renewErr
}

func (q *workerQueue) FinishSummary(ctx context.Context, job domain.SummaryJob, outcome domain.SummaryOutcome, delay time.Duration) error {
	if _, ok := ctx.Deadline(); !ok || ctx.Err() != nil || job.LeaseID != 8 || job.Revision != 3 {
		return domain.ErrConflict
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	q.finished = append(q.finished, outcome)
	q.delay = delay
	return nil
}

type delayedSummaryAI struct {
	usecase.ChatSummarizer
	probes int
}

func (ai *delayedSummaryAI) CheckSummaryReady(ctx context.Context) error {
	ai.probes++
	if ai.probes == 1 {
		<-ctx.Done()
		return ctx.Err()
	}
	return nil
}

func TestSummaryWorkerWaitsBeforeClaim(t *testing.T) {
	for _, tc := range []struct {
		name     string
		wait     time.Duration
		wantDone int
	}{
		{"cancel during probe", time.Second, 0},
		{"cancel during pause", 3500 * time.Millisecond, 0},
		{"ready after timeout", 6 * time.Second, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				env := newGenEnv()
				ai := &delayedSummaryAI{ChatSummarizer: env.summarizer}
				uc := usecase.NewChatSummaryUsecaseWithAI(env.summaries, env.chats, env.accounts, env.messages, ai, nil, 0)
				q := &workerQueue{}
				uc.SetSummaryQueue(q, 0)
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				uc.Enqueue(ctx, genCompanyID, genChatID)
				done := genStartRun(ctx, uc)
				time.Sleep(tc.wait)
				synctest.Wait()
				stop := time.Now()
				cancel()
				<-done
				if time.Since(stop) != 0 || ai.probes != 1+tc.wantDone || len(q.finished) != tc.wantDone ||
					(tc.wantDone == 0 && q.claims != 0) || (tc.wantDone == 1 && q.finished[0] != domain.SummaryDone) {
					t.Fatalf("shutdown=%v probes=%d queue=%+v", time.Since(stop), ai.probes, q)
				}
			})
		})
	}
}

func TestSummaryWorkerOutcomes(t *testing.T) {
	for _, tc := range []struct {
		name     string
		chatID   int64
		attempts int
		err      error
		want     domain.SummaryOutcome
		delay    time.Duration
		calls    int
	}{
		{"success", genChatID, 0, nil, domain.SummaryDone, 0, 1},
		{"missing", genMissingChatID, 0, nil, domain.SummaryDone, 0, 0},
		{"foreign", genForeignChatID, 0, nil, domain.SummaryDone, 0, 0},
		{"personal", genChatID, 0, nil, domain.SummaryDone, 0, 0},
		{"cached", genChatID, 0, nil, domain.SummaryDone, 0, 0},
		{"retry", genChatID, 0, genRetryAfterErr{5 * time.Second}, domain.SummaryRetry, 5 * time.Second, 1},
		{"exhausted", genChatID, 1, genRetryAfterErr{}, domain.SummaryFailed, 0, 1},
		{"permanent", genChatID, 0, domain.ErrBadGateway, domain.SummaryFailed, 0, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				env := newGenEnv()
				uc := env.uc(0)
				if tc.name == "personal" {
					chats := &personalChatTestRepo{genChatRepo: env.chats, personal: true}
					uc = usecase.NewChatSummaryUsecaseWithAI(env.summaries, chats, env.accounts, env.messages, env.summarizer, nil, 0)
				}
				if tc.name == "cached" {
					genStoreSummary(env, 12)
				}
				if tc.err != nil {
					env.summarizer.fn = func(int, usecase.AnalyzeChatInput) (*usecase.AIAnalysisResult, error) {
						return nil, tc.err
					}
				}
				q := &workerQueue{}
				uc.SetSummaryQueue(q, 0)
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				uc.Enqueue(ctx, 0, tc.chatID)
				uc.Enqueue(ctx, genCompanyID, tc.chatID)
				if uc.QueueLen() != 1 || len(q.jobs) != 1 {
					t.Fatalf("unexpected queue: %+v", q)
				}
				q.jobs[0].Attempts = tc.attempts
				done := genStartRun(ctx, uc)
				synctest.Wait()
				cancel()
				<-done
				if len(q.finished) != 1 || q.finished[0] != tc.want || q.delay != tc.delay || env.summarizer.calls() != tc.calls {
					t.Fatalf("queue=%+v calls=%d", q, env.summarizer.calls())
				}
			})
		})
	}
}

type blockingSummaryAI struct{ canceled bool }

func (ai *blockingSummaryAI) AnalyzeChat(ctx context.Context, _ usecase.AnalyzeChatInput) (*usecase.AIAnalysisResult, error) {
	<-ctx.Done()
	ai.canceled = true
	return nil, ctx.Err()
}

func TestSummaryWorkerLease(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
	}{
		{"shutdown", nil},
		{"lost lease", domain.ErrConflict},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				env := newGenEnv()
				ai := &blockingSummaryAI{}
				uc := usecase.NewChatSummaryUsecaseWithAI(env.summaries, env.chats, env.accounts, env.messages, ai, nil, 0)
				q := &workerQueue{renewErr: tc.err}
				uc.SetSummaryQueue(q, 0)
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				uc.Enqueue(ctx, genCompanyID, genChatID)
				done := genStartRun(ctx, uc)
				time.Sleep(21 * time.Second)
				synctest.Wait()
				cancel()
				<-done
				if tc.err != nil && (!ai.canceled || q.renewals != 1 || len(q.finished) != 0) {
					t.Fatalf("lease loss: canceled=%t queue=%+v", ai.canceled, q)
				}
				if tc.err == nil && (!ai.canceled || q.renewals != 2 || len(q.finished) != 1 || q.finished[0] != domain.SummaryRelease) {
					t.Fatalf("shutdown: canceled=%t queue=%+v", ai.canceled, q)
				}
			})
		})
	}
}

type blockingSummaryStorage struct{ *genSummaryRepo }

func (s blockingSummaryStorage) Upsert(ctx context.Context, companyID int64, summary domain.ChatSummary) error {
	if summary.ChatID == genChatID {
		<-ctx.Done()
		return ctx.Err()
	}
	return s.genSummaryRepo.Upsert(ctx, companyID, summary)
}

func TestSummaryWorkerUpsertTimeoutContinuesQueue(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		env := newGenEnv()
		const nextID = int64(500)
		env.chats.chats[nextID] = domain.Chat{ID: nextID, AccountID: genAccountID}
		env.messages.byChat[nextID] = genMessages(nextID, 15)
		uc := usecase.NewChatSummaryUsecaseWithAI(blockingSummaryStorage{env.summaries}, env.chats, env.accounts, env.messages, env.summarizer, nil, 0)
		q := &workerQueue{}
		uc.SetSummaryQueue(q, 35*time.Second)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		uc.Enqueue(ctx, genCompanyID, genChatID)
		uc.Enqueue(ctx, genCompanyID, nextID)
		done := genStartRun(ctx, uc)
		time.Sleep(34 * time.Second)
		synctest.Wait()
		if renewals, finished := q.counts(); renewals != 3 || finished != 0 {
			t.Fatalf("before deadline: renewals=%d finished=%d", renewals, finished)
		}
		time.Sleep(2 * time.Second)
		synctest.Wait()
		cancel()
		<-done
		if len(q.finished) != 2 || q.finished[0] != domain.SummaryFailed || q.finished[1] != domain.SummaryDone {
			t.Fatalf("unexpected outcomes: %v", q.finished)
		}
		if len(env.summaries.stored) != 1 || env.summaries.stored[nextID].LastMessageID != 15 {
			t.Fatal("expected only the second summary to be saved")
		}
	})
}

func TestSummaryWorkerThousandChatsAndRestart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		env := newGenEnv()
		const total = 1000
		q := &workerQueue{}
		uc := env.uc(0)
		uc.SetSummaryQueue(q, 0)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		for i := range total {
			id := int64(10000 + i)
			env.chats.chats[id] = domain.Chat{ID: id, AccountID: genAccountID}
			env.messages.byChat[id] = genMessages(id, id)
			uc.Enqueue(ctx, genCompanyID, id)
		}
		disabled := usecase.NewChatSummaryUsecase(env.summaries, env.chats, env.accounts)
		disabled.SetSummaryQueue(q, 0)
		disabled.Enqueue(ctx, genCompanyID, genChatID)
		disabled.Run(ctx)
		if disabled.QueueLen() != total || q.claims != 0 {
			t.Fatalf("disabled AI changed queue: pending=%d claims=%d", disabled.QueueLen(), q.claims)
		}
		done := genStartRun(ctx, uc)
		time.Sleep(999 * time.Millisecond)
		synctest.Wait()
		cancel()
		<-done
		if len(q.finished) != 10 {
			t.Fatalf("finished %d in first second", len(q.finished))
		}

		restarted := env.uc(0)
		restarted.SetSummaryQueue(q, 0)
		if restarted.QueueLen() != total-10 {
			t.Fatalf("pending after restart: %d", restarted.QueueLen())
		}
		ctx, stop := context.WithCancel(t.Context())
		defer stop()
		done = genStartRun(ctx, restarted)
		time.Sleep(999 * time.Millisecond)
		synctest.Wait()
		if _, finished := q.counts(); finished != 20 {
			t.Fatalf("finished after restart: %d", finished)
		}
		time.Sleep(99 * time.Second)
		synctest.Wait()
		stop()
		<-done
		if len(q.finished) != total || q.claims != total+1 || env.summarizer.calls() != total {
			t.Fatalf("finished=%d claims=%d calls=%d", len(q.finished), q.claims, env.summarizer.calls())
		}
		upserts, _ := env.summaries.snapshot()
		if len(upserts) != total || len(env.summaries.stored) != total {
			t.Fatalf("writes=%d distinct=%d", len(upserts), len(env.summaries.stored))
		}
		for i, outcome := range q.finished {
			id := int64(10000 + i)
			if outcome != domain.SummaryDone || env.summaries.stored[id].LastMessageID != id {
				t.Fatalf("chat=%d outcome=%s summary missing or stale", id, outcome)
			}
		}
	})
}
