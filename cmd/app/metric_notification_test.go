package main

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"
)

type metricCheckFunc func(context.Context) (int, error)

func (f metricCheckFunc) CheckMetricNotifications(ctx context.Context) (int, error) {
	return f(ctx)
}

func TestMetricNotificationWorker(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		start := time.Now()
		calls := make(chan context.Context)
		retry := make(chan struct{})
		check := metricCheckFunc(func(checkCtx context.Context) (int, error) {
			select {
			case calls <- checkCtx:
			case <-checkCtx.Done():
				return 0, checkCtx.Err()
			}
			select {
			case <-retry:
				return 1, errors.New("partial failure")
			case <-checkCtx.Done():
				return 0, checkCtx.Err()
			}
		})
		done := make(chan struct{})
		go func() {
			defer close(done)
			runMetricNotificationWorker(ctx, check, metricNotificationInterval)
		}()
		expectScan := func(at time.Duration) {
			t.Helper()
			select {
			case checkCtx := <-calls:
				if time.Since(start) != at {
					t.Fatalf("expected scan at %v, got %v", at, time.Since(start))
				}
				if deadline, ok := checkCtx.Deadline(); !ok || deadline.Sub(time.Now()) != 15*time.Minute {
					t.Fatalf("unexpected scan deadline %v", deadline)
				}
			case <-time.After(16 * time.Minute):
				t.Fatal("missing scan")
			}
		}
		expectScan(0)
		retry <- struct{}{}
		expectScan(15 * time.Minute)
		cancel()
		<-done
		if time.Since(start) != 15*time.Minute {
			t.Fatal("shutdown did not interrupt the current scan immediately")
		}
	})
}
