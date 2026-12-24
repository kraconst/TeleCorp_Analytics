package usecase_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/kraconst/GO_server/internal/domain"
	"github.com/kraconst/GO_server/internal/usecase"
)

type firstImportRepoStub struct {
	syncRepositoryStub
	claimImport  func(context.Context, string, time.Duration) (*domain.FirstImport, error)
	finishImport func(context.Context, int64, int64, string, string) error
	getImport    func(context.Context, int64, int64) (domain.FirstImport, error)
	retryImport  func(context.Context, int64, int64) (domain.FirstImport, error)
}

func (s firstImportRepoStub) ClaimFirstImport(ctx context.Context, token string, lease time.Duration) (*domain.FirstImport, error) {
	return s.claimImport(ctx, token, lease)
}

func (s firstImportRepoStub) FinishFirstImport(ctx context.Context, company, account int64, token, failure string) error {
	return s.finishImport(ctx, company, account, token, failure)
}

func (s firstImportRepoStub) GetFirstImport(ctx context.Context, company, account int64) (domain.FirstImport, error) {
	return s.getImport(ctx, company, account)
}

func (s firstImportRepoStub) RetryFirstImport(ctx context.Context, company, account int64) (domain.FirstImport, error) {
	return s.retryImport(ctx, company, account)
}

func TestFirstImportScopeAndManualQueueProtection(t *testing.T) {
	const companyID, accountID = int64(12), int64(27)
	status := domain.FirstImportQueued
	getCount := 0
	syncCount := 0
	repo := firstImportRepoStub{
		syncRepositoryStub: syncRepositoryStub{status: activeForSync},
		getImport: func(_ context.Context, company, account int64) (domain.FirstImport, error) {
			getCount++
			if company != companyID || account != accountID {
				return domain.FirstImport{}, domain.ErrNotFound
			}
			return domain.FirstImport{CompanyID: company, AccountID: account, Status: status}, nil
		},
		retryImport: func(_ context.Context, company, account int64) (domain.FirstImport, error) {
			if company != companyID || account != accountID {
				return domain.FirstImport{}, domain.ErrNotFound
			}
			status = domain.FirstImportQueued
			return domain.FirstImport{CompanyID: company, AccountID: account, Status: status}, nil
		},
	}
	client := syncClientFunc(func(context.Context, int64, int64, func(context.Context, usecase.TelegramAccountReader) error) error {
		syncCount++
		return nil
	})
	u := usecase.NewSyncUsecase(repo, client, usecase.SyncOptions{})
	owner := domain.WithAuthClaims(t.Context(), domain.AuthClaims{CompanyID: companyID, Role: domain.RoleOwner})
	manager := domain.WithAuthClaims(t.Context(), domain.AuthClaims{CompanyID: companyID, Role: domain.RoleManager})
	if _, err := u.GetFirstImport(owner, companyID, 0); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("invalid account accepted: %v", err)
	}
	if _, err := u.GetFirstImport(owner, companyID+1, accountID); !errors.Is(err, domain.ErrForbidden) || getCount != 0 {
		t.Fatalf("foreign owner accessed the import: %v", err)
	}
	if _, err := u.RetryFirstImport(manager, companyID, accountID); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("manager could retry the import: %v", err)
	}
	if _, err := u.GetFirstImport(owner, companyID, accountID+1); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("missing job did not retain not found: %v", err)
	}
	if _, err := u.SyncAccount(owner, companyID, accountID); !errors.Is(err, domain.ErrConflict) || syncCount != 0 {
		t.Fatalf("manual sync started while first import was queued: %v", err)
	}
	status = domain.FirstImportFailed
	if _, err := u.SyncAccount(owner, companyID, accountID); !errors.Is(err, domain.ErrConflict) || syncCount != 0 {
		t.Fatalf("manual sync started before first import retry: %v", err)
	}
	job, err := u.RetryFirstImport(owner, companyID, accountID)
	if err != nil || job.Status != domain.FirstImportQueued {
		t.Fatalf("retry did not return the queued job: %v", err)
	}
	status = domain.FirstImportSucceeded
	if _, err := u.SyncAccount(owner, companyID, accountID); err != nil || syncCount != 1 {
		t.Fatalf("manual sync did not resume after completion: %v", err)
	}
}

func TestFirstImportWorkerReportsNewChatsAndFinishesCurrentLease(t *testing.T) {
	const companyID, accountID = int64(12), int64(27)
	ref := usecase.SyncAccountRef{CompanyID: companyID, AccountID: accountID}
	locks := usecase.NewAccountLocks()
	if !locks.TryLock(ref) {
		t.Fatal("could not acquire simulated enrollment lock")
	}
	var leaseToken string
	var finished bool
	now := time.Now()
	repo := firstImportRepoStub{
		syncRepositoryStub: syncRepositoryStub{
			status: activeForSync,
			checkpoint: func(context.Context, int64, int64, int64) (int64, error) {
				return 0, nil
			},
			importChat: func(_ context.Context, company, account int64, dialog usecase.TelegramDialog, messages []domain.Message) (usecase.SyncDialogResult, error) {
				if company != companyID || account != accountID || len(messages) != 1 {
					t.Fatal("worker imported the wrong account or messages")
				}
				return usecase.SyncDialogResult{ChatID: dialog.TelegramUserID, NewChat: dialog.TelegramUserID == 1, NewMessages: 1}, nil
			},
		},
		claimImport: func(ctx context.Context, token string, lease time.Duration) (*domain.FirstImport, error) {
			if _, ok := ctx.Deadline(); !ok || token == "" || lease <= usecase.SyncTimeout {
				t.Fatal("worker did not bound the claim or use an adequate lease")
			}
			leaseToken = token
			time.AfterFunc(50*time.Millisecond, func() { locks.Unlock(ref) })
			return &domain.FirstImport{CompanyID: companyID, AccountID: accountID, Status: domain.FirstImportRunning}, nil
		},
		finishImport: func(ctx context.Context, company, account int64, token, failure string) error {
			if _, ok := ctx.Deadline(); !ok || company != companyID || account != accountID || token != leaseToken || failure != "" {
				t.Fatal("worker did not finish the same lease after a successful import")
			}
			finished = true
			return nil
		},
	}
	client := syncClientFunc(func(ctx context.Context, _, _ int64, run func(context.Context, usecase.TelegramAccountReader) error) error {
		return run(ctx, telegramHistoryStub{
			dialogs: []usecase.TelegramDialog{{TelegramUserID: 1}, {TelegramUserID: 2}},
			history: func(_ usecase.TelegramDialog, _ int64) ([]domain.Message, error) {
				return []domain.Message{{TelegramMessageID: 1, SentAt: now, Direction: domain.MessageDirectionIn}}, nil
			},
		})
	})
	u := usecase.NewSyncUsecase(repo, client, usecase.SyncOptions{Locks: locks})
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	u.RunFirstImports(ctx, func(ref usecase.SyncAccountRef, result usecase.SyncResult, err error) {
		if !finished || ref.CompanyID != companyID || ref.AccountID != accountID || err != nil ||
			result.ChatsProcessed != 2 || result.NewChats != 1 || result.NewMessages != 2 {
			t.Fatalf("unexpected final result: %+v, %v", result, err)
		}
		cancel()
	})
	if !finished {
		t.Fatal("worker did not run immediately")
	}
}

func TestFirstImportWorkerSanitizesFailureAndPreservesLeaseOnShutdown(t *testing.T) {
	for _, shutdown := range []bool{false, true} {
		label := "provider failure"
		if shutdown {
			label = "shutdown"
		}
		t.Run(label, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			var finished, reported bool
			repo := firstImportRepoStub{
				syncRepositoryStub: syncRepositoryStub{status: activeForSync},
				claimImport: func(context.Context, string, time.Duration) (*domain.FirstImport, error) {
					return &domain.FirstImport{CompanyID: 12, AccountID: 27}, nil
				},
				finishImport: func(_ context.Context, _, _ int64, _, failure string) error {
					if shutdown || failure != "sync_failed" {
						t.Fatalf("unexpected persisted failure: %s", failure)
					}
					finished = true
					return nil
				},
			}
			client := syncClientFunc(func(context.Context, int64, int64, func(context.Context, usecase.TelegramAccountReader) error) error {
				if shutdown {
					cancel()
					return context.Canceled
				}
				return errors.New("synthetic private Telegram diagnostic")
			})
			u := usecase.NewSyncUsecase(repo, client, usecase.SyncOptions{})
			u.RunFirstImports(ctx, func(_ usecase.SyncAccountRef, _ usecase.SyncResult, err error) {
				if shutdown || err == nil || strings.Contains(err.Error(), "private") {
					t.Fatalf("unexpected worker report: %v", err)
				}
				reported = true
				cancel()
			})
			if !shutdown && (!finished || !reported) {
				t.Fatal("worker lost provider failure")
			}
		})
	}
}
