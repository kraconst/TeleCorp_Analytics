package usecase

import (
	"context"
	"errors"
	"log"
	"time"

	"github.com/kraconst/GO_server/internal/domain"
)

const (
	summaryQueueTimeout = 3 * time.Second
	summaryLease        = 30 * time.Second
	summaryMinInterval  = time.Second / 10
)

// SetSummaryQueue подключает сохраняемую очередь до запуска воркера и HTTP-сервера.
// jobTimeout ограничивает всю генерацию, включая запись в БД. По умолчанию — минута.
func (u *ChatSummaryUsecase) SetSummaryQueue(repo SummaryQueueRepository, jobTimeout time.Duration) {
	if isNilDependency(repo) {
		repo = nil
	}
	if jobTimeout <= 0 {
		jobTimeout = time.Minute
	}
	u.durable = repo
	u.jobTimeout = jobTimeout
}

func (u *ChatSummaryUsecase) runSummaryQueue(ctx context.Context) {
	// Do not spend durable job attempts while the AI backend is starting.
	if checker, ok := u.summarizer.(summaryReadinessChecker); ok {
		for ctx.Err() == nil {
			probeCtx, cancel := context.WithTimeout(ctx, summaryQueueTimeout)
			err := checker.CheckSummaryReady(probeCtx)
			cancel()
			if err == nil {
				break
			}
			if ctx.Err() != nil {
				return
			}
			log.Printf("chat summary: waiting for AI readiness: %v", err)
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Second):
			}
		}
	}
	for ctx.Err() == nil {
		claimCtx, cancel := context.WithTimeout(ctx, summaryQueueTimeout)
		job, err := u.durable.ClaimSummary(claimCtx, summaryLease)
		cancel()
		pause := time.Second
		switch {
		case err != nil:
			if ctx.Err() == nil {
				log.Printf("chat summary: claim failed: %v", err)
			}
		case job != nil:
			start := time.Now()
			u.processSummaryLease(ctx, *job)
			pause = summaryMinInterval - time.Since(start)
		}
		if pause > 0 {
			select {
			case <-ctx.Done():
				return
			case <-time.After(pause):
			}
		}
	}
}

func (u *ChatSummaryUsecase) processSummaryLease(ctx context.Context, job domain.SummaryJob) {
	generateCtx, cancel := context.WithTimeout(ctx, u.jobTimeout)
	defer cancel()
	result := make(chan error, 1)
	go func() {
		if err := generateCtx.Err(); err != nil {
			result <- err
			return
		}
		_, err := u.Generate(generateCtx, job.CompanyID, job.ChatID, false)
		if generateCtx.Err() != nil {
			err = generateCtx.Err()
		}
		result <- err
	}()

	ticker := time.NewTicker(summaryLease / 3)
	defer ticker.Stop()
	for {
		select {
		case err := <-result:
			outcome, delay := summaryOutcome(ctx, job, err)
			u.finishSummary(job, outcome, delay)
			return
		case <-ticker.C:
			renewCtx, stop := context.WithTimeout(ctx, summaryQueueTimeout)
			err := u.durable.RenewSummary(renewCtx, job, summaryLease)
			stop()
			if err != nil {
				cancel()
				<-result
				log.Printf("chat summary: renewal failed: company_id=%d chat_id=%d err=%v", job.CompanyID, job.ChatID, err)
				if !errors.Is(err, domain.ErrConflict) {
					u.finishSummary(job, domain.SummaryRelease, 0)
				}
				return
			}
		}
	}
}

func summaryOutcome(ctx context.Context, job domain.SummaryJob, err error) (domain.SummaryOutcome, time.Duration) {
	switch {
	case ctx.Err() != nil:
		return domain.SummaryRelease, 0
	case errors.Is(err, context.DeadlineExceeded):
		log.Printf("chat summary: generation timed out: company_id=%d chat_id=%d", job.CompanyID, job.ChatID)
		return domain.SummaryFailed, 0
	case err == nil, errors.Is(err, errConfirmedPersonalChat), errors.Is(err, domain.ErrNotFound):
		return domain.SummaryDone, 0
	case job.Attempts == 0 && isRetryableAIError(err):
		return domain.SummaryRetry, summaryRetryDelay(err)
	default:
		log.Printf("chat summary: generation failed: company_id=%d chat_id=%d attempts=%d", job.CompanyID, job.ChatID, job.Attempts+1)
		return domain.SummaryFailed, 0
	}
}

func (u *ChatSummaryUsecase) finishSummary(job domain.SummaryJob, outcome domain.SummaryOutcome, delay time.Duration) {
	// При остановке контекст воркера уже отменён. Если запись не удалась,
	// после истечения аренды задача снова станет доступна.
	ctx, cancel := context.WithTimeout(context.Background(), summaryQueueTimeout)
	defer cancel()
	if err := u.durable.FinishSummary(ctx, job, outcome, delay); err != nil {
		log.Printf("chat summary: finish failed: company_id=%d chat_id=%d outcome=%s err=%v", job.CompanyID, job.ChatID, outcome, err)
	}
}
