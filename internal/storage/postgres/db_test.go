package postgres

import (
	"context"
	"errors"
	"testing"
)

func TestRunMigrationsHonorsCanceledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	err := RunMigrations(ctx, nil, "migrations")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
}
