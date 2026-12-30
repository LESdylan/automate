package postgres

import (
	"database/sql"
	"errors"
	"testing"
	"time"

	app "github.com/LESdylan/automate/internal/application"
	rg "github.com/LESdylan/automate/pkg/resourcegovernor"
	"github.com/jackc/pgx/v5/pgconn"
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

func TestGovernorWriteRetriesFromUnmodifiedState(t *testing.T) {
	db := fresh(t)
	ctx := t.Context()
	for _, statement := range []string{
		"CREATE SEQUENCE governor_write_attempts",
		"CREATE FUNCTION deadlock_once() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN IF nextval('governor_write_attempts') = 1 THEN RAISE EXCEPTION 'deadlock' USING ERRCODE = '40P01'; END IF; RETURN NEW; END $$",
		"CREATE TRIGGER deadlock_once BEFORE INSERT OR UPDATE ON governor_state FOR EACH ROW EXECUTE FUNCTION deadlock_once()",
	} {
		if _, err := db.handle.ExecContext(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
	s := db.Governor()
	state, err := s.LoadState(ctx)
	if err != nil {
		t.Fatal(err)
	}
	period := "D#2026-01-01"
	open := rg.Reservation{ID: "a", Periods: []string{period}, State: rg.Open, ValidUntil: time.Now().Add(time.Hour).UTC().Truncate(time.Second), Reserved: rg.ResourceCost{"requests": 1}}
	created, err := s.Create(ctx, open, []rg.Claim{{Period: period}}, state)
	if err != nil || created.ID != open.ID {
		t.Fatalf("create after one deadlock: %q %v", created.ID, err)
	}
	if _, err := db.handle.ExecContext(ctx, "ALTER SEQUENCE governor_write_attempts RESTART"); err != nil {
		t.Fatal(err)
	}
	if state, err = s.LoadState(ctx); err != nil {
		t.Fatal(err)
	}
	settled := time.Now().UTC().Truncate(time.Second)
	released := open
	released.State, released.SettledAt = rg.Released, &settled
	if err := s.Transition(ctx, open, released, state); err != nil {
		t.Fatalf("transition after one deadlock: %v", err)
	}
}
