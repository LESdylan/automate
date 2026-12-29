package postgres

import (
	"database/sql"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	app "github.com/univers42/jobRadar42/internal/application"
	rg "github.com/univers42/jobRadar42/pkg/resourcegovernor"
)

func TestTransactionRetryBounded(t *testing.T) {
	for _, tc := range []struct {
		name  string
		fail  error
		calls int
	}{
		{"serialization", &pgconn.PgError{Code: codeSerializationFailure}, writeAttempts},
		{"deadlock", &pgconn.PgError{Code: codeDeadlockDetected}, writeAttempts},
		{"conflict", app.ErrConflict, 1},
		{"syntax", &pgconn.PgError{Code: "42601"}, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := fresh(t)
			calls := 0
			err := db.write(t.Context(), func(*sql.Tx) error {
				calls++
				return tc.fail
			})
			if calls != tc.calls {
				t.Fatalf("%d attempts, want %d", calls, tc.calls)
			}
			if !errors.Is(err, tc.fail) {
				t.Fatalf("got %v, want %v", err, tc.fail)
			}
		})
	}
}

func TestUniqueViolationIsConflict(t *testing.T) {
	db := fresh(t)
	ctx := t.Context()
	insert := func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "INSERT INTO companies (company_id, name, version) VALUES ('c', 'n', 1)")
		return err
	}
	if err := db.write(ctx, insert); err != nil {
		t.Fatal(err)
	}
	if err := db.write(ctx, insert); !errors.Is(err, app.ErrConflict) {
		t.Fatalf("got %v, want %v", err, app.ErrConflict)
	}
	if err := db.writeGovernor(ctx, insert); !errors.Is(err, rg.ErrConflict) {
		t.Fatalf("got %v, want %v", err, rg.ErrConflict)
	}
}

func TestGovernorConflictIsRetryable(t *testing.T) {
	db := fresh(t)
	ctx := t.Context()
	insert := func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "INSERT INTO governor_state (state_key, mode, reason, pause_paused, pause_manual, pause_reason, pause_actor, snapshot_period, version) VALUES ('GOVERNOR', 'NORMAL', '', false, false, '', '', '', 1)")
		return err
	}
	if err := db.writeGovernor(ctx, insert); err != nil {
		t.Fatal(err)
	}
	err := db.writeGovernor(ctx, func(tx *sql.Tx) error {
		return written(exec(ctx, tx, "UPDATE governor_state SET version = 2 WHERE state_key = 'GOVERNOR' AND version = 99"))
	})
	if !errors.Is(err, rg.ErrConflict) {
		t.Fatalf("got %v, want %v", err, rg.ErrConflict)
	}
}
