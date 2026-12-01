package usecase_test

import (
	"sync"
	"sync/atomic"
	"testing"

	"github.com/kraconst/GO_server/internal/usecase"
)

func TestAccountLocksExcludeSameAccountOnly(t *testing.T) {
	locks := usecase.NewAccountLocks()
	ref := usecase.SyncAccountRef{CompanyID: 1, AccountID: 2}
	if !locks.TryLock(ref) {
		t.Fatal("free lock was not acquired")
	}
	if locks.TryLock(ref) {
		t.Fatal("held lock was acquired twice")
	}
	for _, other := range []usecase.SyncAccountRef{{CompanyID: 2, AccountID: 2}, {CompanyID: 1, AccountID: 3}} {
		if !locks.TryLock(other) {
			t.Fatalf("lock of %+v blocked by %+v", other, ref)
		}
	}
	locks.Unlock(ref)
	locks.Unlock(ref) // releasing a free lock is a no-op
	if !locks.TryLock(ref) {
		t.Fatal("released lock was not acquired again")
	}

	var zero usecase.AccountLocks
	if !zero.TryLock(ref) || zero.TryLock(ref) {
		t.Fatal("zero-value AccountLocks does not behave as an empty registry")
	}
}

func TestAccountLocksConcurrentTryLockAdmitsOneHolder(t *testing.T) {
	locks := usecase.NewAccountLocks()
	ref := usecase.SyncAccountRef{CompanyID: 4, AccountID: 5}
	const workers, rounds = 16, 200
	var holders, maxHolders, acquired atomic.Int64
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range rounds {
				if !locks.TryLock(ref) {
					continue
				}
				acquired.Add(1)
				now := holders.Add(1)
				for {
					seen := maxHolders.Load()
					if now <= seen || maxHolders.CompareAndSwap(seen, now) {
						break
					}
				}
				holders.Add(-1)
				locks.Unlock(ref)
			}
		}()
	}
	wg.Wait()
	if maxHolders.Load() != 1 || acquired.Load() == 0 {
		t.Fatalf("max concurrent holders=%d acquired=%d", maxHolders.Load(), acquired.Load())
	}
	if !locks.TryLock(ref) {
		t.Fatal("lock leaked after concurrent use")
	}
}
