package usecase

import (
	"context"
	"errors"
	"log"
	"time"

	"github.com/kraconst/GO_server/internal/domain"
)

// summaryJob — задача фоновой генерации саммари.
type summaryJob struct {
	companyID int64
	chatID    int64
}

// Enqueue ставит фоновую генерацию саммари в очередь. Сигнатура совпадает с OnChatUpdated.
// Импорт с сохраняемой очередью ставит задачу в своей транзакции без этого callback.
// В режиме очереди в памяти отправка неблокирующая, повторные вызовы объединяются.
func (u *ChatSummaryUsecase) Enqueue(_ context.Context, companyID, chatID int64) {
	if companyID <= 0 || chatID <= 0 {
		log.Printf("chat summary: enqueue dropped, invalid ids: company_id=%d chat_id=%d", companyID, chatID)
		return
	}
	if !u.aiEnabled() {
		return
	}
	if u.durable != nil {
		ctx, cancel := context.WithTimeout(context.Background(), summaryQueueTimeout)
		defer cancel()
		if err := u.durable.EnqueueSummary(ctx, companyID, chatID); err != nil {
			log.Printf("chat summary: enqueue failed: company_id=%d chat_id=%d err=%v", companyID, chatID, err)
		}
		return
	}

	u.mu.Lock()
	defer u.mu.Unlock()
	if _, ok := u.queued[chatID]; ok {
		return
	}
	select {
	case u.queue <- summaryJob{companyID: companyID, chatID: chatID}:
		u.queued[chatID] = struct{}{}
	default:
		log.Printf("chat summary: queue is full (%d), job dropped: company_id=%d chat_id=%d", summaryQueueSize, companyID, chatID)
	}
}

// QueueLen возвращает число задач, ожидающих обработки в очереди саммари.
// При ошибке чтения возвращает -1.
func (u *ChatSummaryUsecase) QueueLen() int {
	return u.QueueLenContext(context.Background())
}

// QueueLenContext возвращает глубину очереди или -1, если измерение недоступно.
// При отключённом AI сохранённые задания остаются в очереди.
func (u *ChatSummaryUsecase) QueueLenContext(ctx context.Context) int {
	if u == nil {
		return 0
	}
	if u.durable != nil {
		ctx, cancel := context.WithTimeout(ctx, summaryQueueTimeout)
		defer cancel()
		depth, err := u.durable.SummaryQueueDepth(ctx)
		if err != nil {
			log.Printf("chat summary: queue depth unavailable: %v", err)
			return -1
		}
		return depth
	}
	return len(u.queue)
}

// Run запускает один воркер на экземпляр сервиса.
func (u *ChatSummaryUsecase) Run(ctx context.Context) {
	if !u.aiEnabled() || !u.worker.TryLock() {
		return
	}
	defer u.worker.Unlock()
	if u.durable != nil {
		u.runSummaryQueue(ctx)
		return
	}
	for {
		select {
		case <-ctx.Done():
			return
		case job := <-u.queue:
			u.mu.Lock()
			delete(u.queued, job.chatID)
			u.mu.Unlock()
			if ctx.Err() != nil {
				return
			}
			u.processJob(ctx, job)
		}
	}
}

// processJob выполняет генерацию с force=false и ровно одним повтором для retryable-ошибок AI (D6, Q7).
func (u *ChatSummaryUsecase) processJob(ctx context.Context, job summaryJob) {
	_, err := u.Generate(ctx, job.companyID, job.chatID, false)
	if err == nil || errors.Is(err, errConfirmedPersonalChat) {
		return
	}
	if isRetryableAIError(err) {
		timer := time.NewTimer(summaryRetryDelay(err))
		select {
		case <-ctx.Done():
			timer.Stop()
			log.Printf("chat summary: background retry canceled: company_id=%d chat_id=%d err=%v", job.companyID, job.chatID, err)
			return
		case <-timer.C:
		}
		_, err = u.Generate(ctx, job.companyID, job.chatID, false)
		if err == nil || errors.Is(err, errConfirmedPersonalChat) {
			return
		}
	}
	log.Printf("chat summary: background generation failed: company_id=%d chat_id=%d err=%v", job.companyID, job.chatID, err)
}

// isRetryableAIError: повтор только для ошибок, помеченных ErrAIRetryable (2A-13, Q7):
// 429, любой 5xx провайдера и сетевые ошибки; классификацию выполняет AI-адаптер.
// Таймаут и ошибка чтения тела после 2xx (ErrUnavailable без маркера), ErrBadGateway,
// ErrValidation и ErrNotFound не повторяются.
func isRetryableAIError(err error) bool {
	if !errors.Is(err, ErrAIRetryable) {
		return false
	}
	return !errors.Is(err, domain.ErrBadGateway) &&
		!errors.Is(err, domain.ErrValidation) &&
		!errors.Is(err, domain.ErrNotFound)
}

// summaryRetryDelay возвращает Retry-After провайдера, если он есть и не больше 10s, иначе 2s.
func summaryRetryDelay(err error) time.Duration {
	var ra RetryAfterError
	if errors.As(err, &ra) {
		if d := ra.RetryAfter(); d >= 0 && d <= summaryMaxRetryAfter {
			return d
		}
	}
	return summaryRetryBackoff
}
