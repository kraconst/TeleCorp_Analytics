package usecase

import "sync"

// AccountLocks coordinates in-process work on one account (sync, session
// activation and disconnect) keyed by SyncAccountRef. It is non-blocking:
// callers that may wait poll TryLock within their own deadline. The registry
// lives in process memory, so it assumes a single API replica.
// The zero value is ready to use; AccountLocks must not be copied after use.
type AccountLocks struct {
	mu   sync.Mutex
	held map[SyncAccountRef]struct{}
}

// NewAccountLocks returns an empty lock registry safe for concurrent use.
func NewAccountLocks() *AccountLocks {
	return &AccountLocks{held: make(map[SyncAccountRef]struct{})}
}

// TryLock acquires the account lock and reports whether it was free.
func (l *AccountLocks) TryLock(ref SyncAccountRef) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if _, exists := l.held[ref]; exists {
		return false
	}
	if l.held == nil {
		l.held = make(map[SyncAccountRef]struct{})
	}
	l.held[ref] = struct{}{}
	return true
}

// Unlock releases the account lock. Releasing a free lock is a no-op.
func (l *AccountLocks) Unlock(ref SyncAccountRef) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.held, ref)
}
