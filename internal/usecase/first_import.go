package usecase

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/kraconst/GO_server/internal/domain"
)

const (
	firstImportPollInterval = 2 * time.Second
	firstImportDBTimeout    = 5 * time.Second
	firstImportLease        = SyncTimeout + time.Minute
)

func (u *SyncUsecase) GetFirstImport(ctx context.Context, companyID, accountID int64) (domain.FirstImport, error) {
	if err := validateSyncScope(ctx, companyID, accountID); err != nil {
		return domain.FirstImport{}, err
	}
	repo := u.firstImportRepository()
	if repo == nil {
		return domain.FirstImport{}, ErrTelegramUnavailable
	}
	return repo.GetFirstImport(ctx, companyID, accountID)
}

func (u *SyncUsecase) RetryFirstImport(ctx context.Context, companyID, accountID int64) (domain.FirstImport, error) {
	if err := validateSyncScope(ctx, companyID, accountID); err != nil {
		return domain.FirstImport{}, err
	}
	repo := u.firstImportRepository()
	if repo == nil || isNilDependency(u.telegram) {
		return domain.FirstImport{}, ErrTelegramUnavailable
	}
	return repo.RetryFirstImport(ctx, companyID, accountID)
}

func (u *SyncUsecase) firstImportRepository() FirstImportRepository {
	if u == nil {
		return nil
	}
	repo, ok := u.repo.(FirstImportRepository)
	if !ok || isNilDependency(repo) {
		return nil
	}
	return repo
}

func (u *SyncUsecase) checkFirstImport(ctx context.Context, ref SyncAccountRef) error {
	repo := u.firstImportRepository()
	if repo == nil {
		return nil
	}
	job, err := repo.GetFirstImport(ctx, ref.CompanyID, ref.AccountID)
	if errors.Is(err, domain.ErrNotFound) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("get first import before sync: %w", err)
	}
	if job.Status != domain.FirstImportSucceeded {
		return fmt.Errorf("%w: complete the first account import before syncing", domain.ErrConflict)
	}
	return nil
}

// RunFirstImports services pending jobs even when periodic synchronization is
// disabled. An interrupted job can be claimed again after its lease expires.
func (u *SyncUsecase) RunFirstImports(ctx context.Context, report func(SyncAccountRef, SyncResult, error)) {
	repo := u.firstImportRepository()
	if repo == nil || isNilDependency(u.telegram) {
		return
	}
	ticker := time.NewTicker(firstImportPollInterval)
	defer ticker.Stop()
	for ctx.Err() == nil {
		ref, result, err := u.runFirstImport(ctx, repo)
		if ctx.Err() == nil && report != nil && (ref.AccountID != 0 || err != nil) {
			report(ref, result, err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (u *SyncUsecase) runFirstImport(ctx context.Context, repo FirstImportRepository) (SyncAccountRef, SyncResult, error) {
	var tokenBytes [16]byte
	rand.Read(tokenBytes[:])
	leaseToken := hex.EncodeToString(tokenBytes[:])
	claimCtx, cancelClaim := context.WithTimeout(ctx, firstImportDBTimeout)
	job, err := repo.ClaimFirstImport(claimCtx, leaseToken, firstImportLease)
	cancelClaim()
	if err != nil {
		return SyncAccountRef{}, SyncResult{}, fmt.Errorf("claim first import: %w", err)
	}
	if job == nil {
		return SyncAccountRef{}, SyncResult{}, nil
	}
	ref := SyncAccountRef{CompanyID: job.CompanyID, AccountID: job.AccountID}
	var result SyncResult
	attemptCtx, cancelAttempt := context.WithTimeout(ctx, SyncTimeout)
	syncErr := u.waitForImportLock(attemptCtx, ref)
	if syncErr == nil {
		// Keep session changes serialized until the job's new state is saved.
		defer u.release(ref)
		result, syncErr = u.syncLockedAccount(attemptCtx, ref, true)
	}
	cancelAttempt()
	if ctx.Err() != nil {
		return ref, result, ctx.Err()
	}
	failure := firstImportFailure(syncErr)
	finishCtx, cancelFinish := context.WithTimeout(ctx, firstImportDBTimeout)
	defer cancelFinish()
	if err := repo.FinishFirstImport(finishCtx, ref.CompanyID, ref.AccountID, leaseToken, failure); err != nil {
		return ref, result, fmt.Errorf("finish first import: %w", err)
	}
	if failure != "" {
		return ref, result, errors.New(failure)
	}
	return ref, result, nil
}

func (u *SyncUsecase) waitForImportLock(ctx context.Context, ref SyncAccountRef) error {
	// Enrollment can still hold the lock after committing the queued job.
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for ctx.Err() == nil {
		if u.claim(ref) {
			return nil
		}
		select {
		case <-ctx.Done():
		case <-ticker.C:
		}
	}
	return ctx.Err()
}

func firstImportFailure(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, ErrTelegramSessionInvalid), errors.Is(err, ErrTelegramSessionMissing):
		return "session_invalid"
	case errors.Is(err, context.DeadlineExceeded):
		return "timed_out"
	default:
		return "sync_failed"
	}
}
