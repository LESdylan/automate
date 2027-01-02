package sqlstore

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	app "github.com/LESdylan/automate/internal/application"
	rg "github.com/LESdylan/automate/pkg/resourcegovernor"
)

type Dialect struct {
	Name            string
	ForUpdate       string
	Greatest        string
	OpenPeriodsSQL  string
	MinTime         any
	Rebind          func(string) string
	TimeArg         func(time.Time) any
	ScanTime        func(any) (time.Time, error)
	EncodeTimestamp func(time.Time) int64
	DecodeTimestamp func(int64) time.Time
}

func RebindDollar(query string) string {
	var b strings.Builder
	b.Grow(len(query) + 8)
	n := 0
	for i := range len(query) {
		if query[i] == '?' {
			n++
			b.WriteByte('$')
			b.WriteString(strconv.Itoa(n))
			continue
		}
		b.WriteByte(query[i])
	}
	return b.String()
}

type DB struct {
	handle        *sql.DB
	dialect       Dialect
	stmts         statements
	write         func(context.Context, func(*sql.Tx) error) error
	writeGovernor func(context.Context, func(*sql.Tx) error) error
	mu            sync.RWMutex
	clock         app.Clock
}

type systemClock struct{}

func (systemClock) Now() time.Time { return time.Now() }

func New(handle *sql.DB, dialect Dialect, write, writeGovernor func(context.Context, func(*sql.Tx) error) error) *DB {
	return &DB{
		handle:        handle,
		dialect:       dialect,
		stmts:         prepareStatements(dialect),
		write:         write,
		writeGovernor: writeGovernor,
		clock:         systemClock{},
	}
}

func (db *DB) Close() error {
	if err := db.handle.Close(); err != nil {
		return fmt.Errorf("close %s: %w", db.dialect.Name, err)
	}
	return nil
}

func (db *DB) SetClock(clock app.Clock) {
	db.mu.Lock()
	defer db.mu.Unlock()
	db.clock = clock
}

func (db *DB) now() time.Time {
	db.mu.RLock()
	defer db.mu.RUnlock()
	return db.clock.Now()
}

func (db *DB) Sources() app.SourceStore           { return store{db: db} }
func (db *DB) Jobs() app.JobStore                 { return store{db: db} }
func (db *DB) Matches() app.MatchStore            { return store{db: db} }
func (db *DB) Applications() app.ApplicationStore { return store{db: db} }
func (db *DB) Outbox() app.OutboxStore            { return store{db: db} }
func (db *DB) Events() app.EventStore             { return store{db: db} }
func (db *DB) State() app.StateStore              { return store{db: db} }
func (db *DB) Tasks() app.TaskStore               { return store{db: db} }
func (db *DB) Governor() rg.Store                 { return store{db: db} }

type store struct{ db *DB }

const sqlSelect = "SELECT "

var (
	_ app.SourceStore      = store{}
	_ app.JobStore         = store{}
	_ app.MatchStore       = store{}
	_ app.ApplicationStore = store{}
	_ app.OutboxStore      = store{}
	_ app.EventStore       = store{}
	_ app.StateStore       = store{}
	_ app.TaskStore        = store{}
	_ rg.Store             = store{}
)

type session interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func (db *DB) exec(ctx context.Context, s session, query string, args ...any) (int64, error) {
	result, err := s.ExecContext(ctx, query, args...)
	if err != nil {
		return 0, fmt.Errorf("%s exec: %w", db.dialect.Name, err)
	}
	n, err := result.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("%s rows affected: %w", db.dialect.Name, err)
	}
	return n, nil
}

func written(n int64, err error) error {
	if err != nil {
		return err
	}
	if n != 1 {
		return app.ErrConflict
	}
	return nil
}

func (db *DB) writable(ctx context.Context, s session) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	want, ok := app.LeaseFromContext(ctx)
	if !ok {
		return nil
	}
	current, err := db.leaseRow(ctx, s, db.stmts.selectLeaseLock, want.Name)
	if err != nil {
		return err
	}
	if !owns(current, want) || !db.now().Before(current.ValidUntil) {
		return app.ErrConflict
	}
	return nil
}

type relation struct {
	insert string
	update string
}

func newRelation(bind func(string) string, name, columns string, key int) relation {
	names := strings.Split(columns, ", ")
	values := names[key : len(names)-1]
	args := make([]string, len(names)-1)
	for i := range args {
		args[i] = "?"
	}
	sets := make([]string, 0, len(values)+1)
	for _, column := range values {
		sets = append(sets, column+" = excluded."+column)
	}
	insert := "INSERT INTO " + name + " (" + columns + ") VALUES (" + strings.Join(args, ", ") + ", 1) ON CONFLICT (" +
		strings.Join(names[:key], ", ") + ") DO UPDATE SET " + strings.Join(append(sets, "version = 1"), ", ") + " WHERE " + name + ".version = 0"
	updates := make([]string, 0, len(values)+1)
	for _, column := range values {
		updates = append(updates, column+" = ?")
	}
	where := make([]string, 0, key+1)
	for _, column := range names[:key] {
		where = append(where, column+" = ?")
	}
	where = append(where, "version = ?")
	update := "UPDATE " + name + " SET " + strings.Join(append(updates, "version = version + 1"), ", ") + " WHERE " + strings.Join(where, " AND ")
	return relation{insert: bind(insert), update: bind(update)}
}

func (db *DB) put(ctx context.Context, s session, expected int64, rel relation, vals []any, key ...any) error {
	if expected == 0 {
		return written(db.exec(ctx, s, rel.insert, append(slices.Clone(key), vals...)...))
	}
	return written(db.exec(ctx, s, rel.update, append(append(slices.Clone(vals), key...), expected)...))
}

type statements struct {
	purgeDedup              string
	purgeMembers            string
	purgeJobs               string
	purgeOutbox             string
	purgeIntents            string
	purgeTasks              string
	purgeDecrementEvents    string
	insertEvent             string
	selectEvent             string
	selectExpiredMaxEvent   string
	deleteExpiredEvents     string
	updateEventsLost        string
	selectEventIdempotency  string
	deleteEvent             string
	listEvents              string
	source                  relation
	getSource               string
	sourceVersion           string
	listSources             string
	company                 relation
	getCompany              string
	companyVersion          string
	saveState               string
	readState               string
	saveLease               string
	selectLease             string
	selectLeaseLock         string
	saveCursor              string
	selectCursor            string
	selectCursorLock        string
	saveOffset              string
	selectOffset            string
	selectOffsetLock        string
	insertOutbox            string
	selectOutbox            string
	selectOutboxIntent      string
	insertOutboxIntent      string
	listDueOutbox           string
	claimOutbox             string
	deleteOutbox            string
	job                     relation
	getJob                  string
	getJobLock              string
	member                  relation
	selectMember            string
	listMembers             string
	listJobMembers          string
	selectDedup             string
	upsertDedup             string
	deleteDedup             string
	listDedup               string
	user                    relation
	getUser                 string
	userVersion             string
	profile                 relation
	getProfile              string
	profileVersion          string
	preferences             relation
	getPreferences          string
	preferencesVersion      string
	insertMatch             string
	updateMatch             string
	selectMatch             string
	selectMatchLock         string
	getMatchByJob           string
	matchVersion            string
	listMatches             string
	application             relation
	selectApplication       string
	getApplication          string
	listApplications        string
	feedback                relation
	selectFeedback          string
	getFeedback             string
	listFeedback            string
	saveGovernor            string
	selectGovernor          string
	selectGovernorLock      string
	purgeReservations       string
	purgeLedger             string
	compactLedger           string
	openPeriods             string
	saveCounters            string
	selectCounters          string
	selectCountersLock      string
	selectLedger            string
	selectLedgerLock        string
	saveLedger              string
	saveReservation         string
	selectReservation       string
	selectReservationLock   string
	listExpiredReservations string
	insertTask              string
	listTasks               string
	selectTaskLock          string
	updateTask              string
	finishTask              string
	deleteTask              string
}

func prepareStatements(d Dialect) statements {
	bind := d.Rebind
	if bind == nil {
		bind = func(q string) string { return q }
	}
	lock := func(q string) string { return bind(q) + d.ForUpdate }
	return statements{
		purgeDedup:              bind("DELETE FROM dedup_keys WHERE (kind, hash, job_id) IN (SELECT d.kind, d.hash, d.job_id FROM dedup_keys d LEFT JOIN jobs j ON j.job_id = d.job_id WHERE j.job_id IS NULL OR (j.expires_at IS NOT NULL AND j.expires_at <= ?) OR (j.expired_at IS NOT NULL AND j.expired_at <= ?) LIMIT ?)"),
		purgeMembers:            bind("DELETE FROM source_memberships WHERE (source_id, external_id) IN (SELECT source_id, external_id FROM source_memberships WHERE ended_at IS NOT NULL AND ended_at <= ? ORDER BY ended_at, source_id, external_id LIMIT ?)"),
		purgeJobs:               bind("DELETE FROM jobs WHERE job_id IN (SELECT job_id FROM jobs WHERE expired_at IS NOT NULL AND expired_at <= ? ORDER BY expired_at, job_id LIMIT ?)"),
		purgeOutbox:             bind("DELETE FROM notification_outbox WHERE (due_at, id) IN (SELECT due_at, id FROM notification_outbox WHERE expires_at <= ? ORDER BY expires_at, id LIMIT ?)"),
		purgeIntents:            bind("DELETE FROM notification_intents WHERE id IN (SELECT id FROM notification_intents WHERE expires_at <= ? ORDER BY expires_at, id LIMIT ?)"),
		purgeTasks:              bind("DELETE FROM private_tasks WHERE task_id IN (SELECT task_id FROM private_tasks WHERE expires_at <= ? ORDER BY expires_at, task_id LIMIT ?)"),
		purgeDecrementEvents:    bind("UPDATE system_state SET event_count = " + d.Greatest + "(event_count - ?, 0) WHERE state_key = 'STATE'"),
		insertEvent:             bind("INSERT INTO integration_events (" + eventColumns + ") VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)"),
		selectEvent:             lock(sqlSelect + eventColumns + " FROM integration_events WHERE id = ?"),
		selectExpiredMaxEvent:   bind("SELECT COALESCE(MAX(id), '') FROM (SELECT id FROM integration_events WHERE expires_at <= ? ORDER BY expires_at, id LIMIT ?) AS expired"),
		deleteExpiredEvents:     bind("DELETE FROM integration_events WHERE id IN (SELECT id FROM integration_events WHERE expires_at <= ? ORDER BY expires_at, id LIMIT ?)"),
		updateEventsLost:        bind("UPDATE system_state SET events_lost_through = " + d.Greatest + "(events_lost_through, ?) WHERE state_key = 'STATE'"),
		selectEventIdempotency:  bind("SELECT id FROM integration_events WHERE idempotency_key = ?"),
		deleteEvent:             bind("DELETE FROM integration_events WHERE id = ?"),
		listEvents:              bind(sqlSelect + eventColumns + " FROM integration_events WHERE id > ? ORDER BY id LIMIT ?"),
		source:                  newRelation(bind, "sources", sourceColumns, 1),
		getSource:               bind(sqlSelect + sourceColumns + " FROM sources WHERE source_id = ?"),
		sourceVersion:           lock("SELECT version FROM sources WHERE source_id = ?"),
		listSources:             bind(sqlSelect + sourceColumns + " FROM sources WHERE source_id > ? ORDER BY source_id LIMIT ?"),
		company:                 newRelation(bind, "companies", companyColumns, 1),
		getCompany:              bind(sqlSelect + companyColumns + " FROM companies WHERE company_id = ?"),
		companyVersion:          lock("SELECT version FROM companies WHERE company_id = ?"),
		saveState:               bind("INSERT INTO system_state (state_key, " + stateColumns + ") VALUES ('STATE', ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT (state_key) DO UPDATE SET paused = excluded.paused, manual_pause = excluded.manual_pause, reason = excluded.reason, actor = excluded.actor, changed_at = excluded.changed_at, mode = excluded.mode, margin_since = excluded.margin_since, notice_version = excluded.notice_version, event_count = excluded.event_count, host_cooldowns = excluded.host_cooldowns, events_lost_through = excluded.events_lost_through, version = excluded.version WHERE system_state.version = excluded.version - 1"),
		readState:               lock(sqlSelect + stateColumns + " FROM system_state WHERE state_key = 'STATE'"),
		saveLease:               bind("INSERT INTO scheduler_leases (" + leaseColumns + ") VALUES (?, ?, ?, ?, ?, ?) ON CONFLICT (name) DO UPDATE SET owner = excluded.owner, fence = excluded.fence, acquired_at = excluded.acquired_at, valid_until = excluded.valid_until, version = excluded.version WHERE scheduler_leases.version = excluded.version - 1"),
		selectLease:             bind(sqlSelect + leaseColumns + " FROM scheduler_leases WHERE name = ?"),
		selectLeaseLock:         lock(sqlSelect + leaseColumns + " FROM scheduler_leases WHERE name = ?"),
		saveCursor:              bind("INSERT INTO cursors (consumer, after_id, version) VALUES (?, ?, ?) ON CONFLICT (consumer) DO UPDATE SET after_id = excluded.after_id, version = excluded.version WHERE cursors.version = excluded.version - 1"),
		selectCursor:            bind("SELECT consumer, after_id, version FROM cursors WHERE consumer = ?"),
		selectCursorLock:        lock("SELECT consumer, after_id, version FROM cursors WHERE consumer = ?"),
		saveOffset:              bind("INSERT INTO telegram_offsets (bot_key, next_update_id, version) VALUES ('OFFSET', ?, ?) ON CONFLICT (bot_key) DO UPDATE SET next_update_id = excluded.next_update_id, version = excluded.version WHERE telegram_offsets.version = excluded.version - 1"),
		selectOffset:            bind("SELECT next_update_id, version FROM telegram_offsets WHERE bot_key = 'OFFSET'"),
		selectOffsetLock:        lock("SELECT next_update_id, version FROM telegram_offsets WHERE bot_key = 'OFFSET'"),
		insertOutbox:            bind("INSERT INTO notification_outbox (" + outboxColumns + ") VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)"),
		selectOutbox:            lock(sqlSelect + outboxColumns + " FROM notification_outbox WHERE due_at = ? AND id = ?"),
		selectOutboxIntent:      lock("SELECT digest FROM notification_intents WHERE id = ?"),
		insertOutboxIntent:      bind("INSERT INTO notification_intents (id, digest, expires_at) VALUES (?, ?, ?)"),
		listDueOutbox:           bind(sqlSelect + outboxColumns + " FROM notification_outbox WHERE (due_at, id) > (?, ?) AND due_at <= ? ORDER BY due_at, id LIMIT ?"),
		claimOutbox:             bind("UPDATE notification_outbox SET dispatch_state = 'in_flight', attempts = attempts + 1, version = version + 1 WHERE due_at = ? AND id = ? AND version = ? AND dispatch_state = 'pending'"),
		deleteOutbox:            bind("DELETE FROM notification_outbox WHERE due_at = ? AND id = ?"),
		job:                     newRelation(bind, "jobs", jobColumns, 1),
		getJob:                  bind(sqlSelect + jobColumns + " FROM jobs WHERE job_id = ?"),
		getJobLock:              lock(sqlSelect + jobColumns + " FROM jobs WHERE job_id = ?"),
		member:                  newRelation(bind, "source_memberships", memberColumns, 2),
		selectMember:            lock(sqlSelect + memberColumns + " FROM source_memberships WHERE source_id = ? AND external_id = ?"),
		listMembers:             bind(sqlSelect + memberColumns + " FROM source_memberships WHERE source_id = ? AND external_id > ? ORDER BY external_id LIMIT ?"),
		listJobMembers:          bind(sqlSelect + memberColumns + " FROM source_memberships WHERE job_id = ? AND (source_id, external_id) > (?, ?) ORDER BY source_id, external_id LIMIT ?"),
		selectDedup:             lock("SELECT kind, hash, job_id, version FROM dedup_keys WHERE kind = ? AND hash = ? AND job_id = ?"),
		upsertDedup:             bind("INSERT INTO dedup_keys (kind, hash, job_id, version) VALUES (?, ?, ?, 1) ON CONFLICT (kind, hash, job_id) DO UPDATE SET version = 1"),
		deleteDedup:             bind("DELETE FROM dedup_keys WHERE kind = ? AND hash = ? AND job_id = ?"),
		listDedup:               bind("SELECT d.kind, d.hash, d.job_id, d.version, j.version, j.expires_at, j.expired_at FROM dedup_keys d LEFT JOIN jobs j ON j.job_id = d.job_id WHERE d.kind = ? AND d.hash = ? AND d.job_id > ? ORDER BY d.job_id LIMIT ?"),
		user:                    newRelation(bind, "users", userColumns, 1),
		getUser:                 bind(sqlSelect + userColumns + " FROM users WHERE user_id = ?"),
		userVersion:             lock("SELECT version FROM users WHERE user_id = ?"),
		profile:                 newRelation(bind, "candidate_profiles", profileColumns, 1),
		getProfile:              bind(sqlSelect + profileColumns + " FROM candidate_profiles WHERE user_id = ?"),
		profileVersion:          lock("SELECT version FROM candidate_profiles WHERE user_id = ?"),
		preferences:             newRelation(bind, "user_preferences", preferencesColumns, 1),
		getPreferences:          bind(sqlSelect + preferencesColumns + " FROM user_preferences WHERE user_id = ?"),
		preferencesVersion:      lock("SELECT version FROM user_preferences WHERE user_id = ?"),
		insertMatch:             bind("INSERT INTO job_matches (" + matchColumns + ") VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT (user_id, inverted_time, job_id) DO UPDATE SET job_hash = excluded.job_hash, profile_version = excluded.profile_version, preferences_version = excluded.preferences_version, verdicts = excluded.verdicts, score = excluded.score, rejected = excluded.rejected, explanation = excluded.explanation, matched_skills = excluded.matched_skills, missing_skills = excluded.missing_skills, intent_id = excluded.intent_id, notification = excluded.notification, version = excluded.version WHERE job_matches.version = excluded.version - 1"),
		updateMatch:             bind("UPDATE job_matches SET job_hash = ?, profile_version = ?, preferences_version = ?, verdicts = ?, score = ?, rejected = ?, explanation = ?, matched_skills = ?, missing_skills = ?, intent_id = ?, notification = ?, version = version + 1 WHERE user_id = ? AND inverted_time = ? AND job_id = ? AND version = ?"),
		selectMatch:             bind(sqlSelect + matchColumns + " FROM job_matches WHERE user_id = ? AND inverted_time = ? AND job_id = ?"),
		selectMatchLock:         lock(sqlSelect + matchColumns + " FROM job_matches WHERE user_id = ? AND inverted_time = ? AND job_id = ?"),
		getMatchByJob:           bind(sqlSelect + matchColumns + " FROM job_matches WHERE user_id = ? AND job_id = ?"),
		matchVersion:            lock("SELECT inverted_time FROM job_matches WHERE user_id = ? AND job_id = ?"),
		listMatches:             bind(sqlSelect + matchColumns + " FROM job_matches WHERE user_id = ? AND (inverted_time, job_id) > (?, ?) ORDER BY inverted_time, job_id LIMIT ?"),
		application:             newRelation(bind, "applications", applicationColumns, 2),
		selectApplication:       lock(sqlSelect + applicationColumns + " FROM applications WHERE user_id = ? AND job_id = ?"),
		getApplication:          bind(sqlSelect + applicationColumns + " FROM applications WHERE user_id = ? AND job_id = ?"),
		listApplications:        bind(sqlSelect + applicationColumns + " FROM applications WHERE user_id = ? AND job_id > ? ORDER BY job_id LIMIT ?"),
		feedback:                newRelation(bind, "user_feedback", feedbackColumns, 2),
		selectFeedback:          lock(sqlSelect + feedbackColumns + " FROM user_feedback WHERE user_id = ? AND job_id = ?"),
		getFeedback:             bind(sqlSelect + feedbackColumns + " FROM user_feedback WHERE user_id = ? AND job_id = ?"),
		listFeedback:            bind(sqlSelect + feedbackColumns + " FROM user_feedback WHERE user_id = ? AND job_id > ? ORDER BY job_id LIMIT ?"),
		saveGovernor:            bind("INSERT INTO governor_state (state_key, " + governorColumns + ") VALUES ('GOVERNOR', ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT (state_key) DO UPDATE SET mode = excluded.mode, reason = excluded.reason, margin_since = excluded.margin_since, pause_paused = excluded.pause_paused, pause_manual = excluded.pause_manual, pause_reason = excluded.pause_reason, pause_actor = excluded.pause_actor, pause_changed_at = excluded.pause_changed_at, snapshot_period = excluded.snapshot_period, snapshot_sampled_at = excluded.snapshot_sampled_at, snapshot_actual = excluded.snapshot_actual, snapshot_forecast = excluded.snapshot_forecast, snapshot_limits = excluded.snapshot_limits, opened_periods = excluded.opened_periods, last_acted_at = excluded.last_acted_at, latest_ledger_day = excluded.latest_ledger_day, last_recovery = excluded.last_recovery, version = excluded.version WHERE governor_state.version = excluded.version - 1"),
		selectGovernor:          bind(sqlSelect + governorColumns + " FROM governor_state WHERE state_key = 'GOVERNOR'"),
		selectGovernorLock:      lock(sqlSelect + governorColumns + " FROM governor_state WHERE state_key = 'GOVERNOR'"),
		purgeReservations:       bind("DELETE FROM resource_reservations WHERE reservation_id IN (SELECT reservation_id FROM resource_reservations WHERE expires_at IS NOT NULL AND expires_at <= ? ORDER BY expires_at, reservation_id LIMIT ?)"),
		purgeLedger:             bind("DELETE FROM resource_usage_ledger WHERE (month, day) IN (SELECT month, day FROM resource_usage_ledger WHERE expires_at <= ? ORDER BY expires_at, month, day LIMIT ?)"),
		compactLedger:           bind("UPDATE resource_usage_ledger SET buckets = NULL WHERE (month, day) IN (SELECT month, day FROM resource_usage_ledger WHERE buckets IS NOT NULL AND compact_at <= ? ORDER BY compact_at, month, day LIMIT ?)"),
		openPeriods:             d.OpenPeriodsSQL,
		saveCounters:            bind("INSERT INTO resource_quotas (period_key, claimed, used, version) VALUES (?, ?, ?, ?) ON CONFLICT (period_key) DO UPDATE SET claimed = excluded.claimed, used = excluded.used, version = excluded.version WHERE resource_quotas.version = excluded.version - 1"),
		selectCounters:          bind("SELECT claimed, used, version FROM resource_quotas WHERE period_key = ?"),
		selectCountersLock:      lock("SELECT claimed, used, version FROM resource_quotas WHERE period_key = ?"),
		selectLedger:            bind("SELECT totals, buckets FROM resource_usage_ledger WHERE month = ? AND day = ?"),
		selectLedgerLock:        lock("SELECT totals, buckets FROM resource_usage_ledger WHERE month = ? AND day = ?"),
		saveLedger:              bind("INSERT INTO resource_usage_ledger (month, day, totals, buckets, expires_at, compact_at) VALUES (?, ?, ?, ?, ?, ?) ON CONFLICT (month, day) DO UPDATE SET totals = excluded.totals, buckets = excluded.buckets, expires_at = excluded.expires_at, compact_at = excluded.compact_at"),
		saveReservation:         bind("INSERT INTO resource_reservations (" + reservationColumns + ", expires_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT (reservation_id) DO UPDATE SET periods = excluded.periods, reserved = excluded.reserved, actual = excluded.actual, state = excluded.state, emergency = excluded.emergency, valid_until = excluded.valid_until, started_at = excluded.started_at, settled_at = excluded.settled_at, start_blocked = excluded.start_blocked, expires_at = excluded.expires_at"),
		selectReservation:       bind(sqlSelect + reservationColumns + " FROM resource_reservations WHERE reservation_id = ?"),
		selectReservationLock:   lock(sqlSelect + reservationColumns + " FROM resource_reservations WHERE reservation_id = ?"),
		listExpiredReservations: bind(sqlSelect + reservationColumns + " FROM resource_reservations WHERE state = ? AND valid_until <= ? ORDER BY valid_until, reservation_id LIMIT ?"),
		insertTask:              bind("INSERT INTO private_tasks (" + taskColumns + ") VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 1) ON CONFLICT (task_id) DO UPDATE SET recipe = excluded.recipe, user_id = excluded.user_id, job_id = excluded.job_id, state = excluded.state, attempts = excluded.attempts, parts_sent = excluded.parts_sent, failed = excluded.failed, result = excluded.result, tool = excluded.tool, created_at = excluded.created_at, updated_at = excluded.updated_at, expires_at = excluded.expires_at, version = 1 WHERE private_tasks.expires_at <= ?"),
		listTasks:               bind(sqlSelect + taskColumns + " FROM private_tasks WHERE state = ? AND expires_at > ? ORDER BY created_at, task_id LIMIT ?"),
		selectTaskLock:          lock(sqlSelect + taskColumns + " FROM private_tasks WHERE task_id = ?"),
		updateTask:              bind("UPDATE private_tasks SET recipe = ?, user_id = ?, job_id = ?, attempts = ?, parts_sent = ?, failed = ?, result = ?, tool = ?, created_at = ?, updated_at = ?, expires_at = ?, version = version + 1 WHERE task_id = ? AND state = ? AND version = ?"),
		finishTask:              bind("UPDATE private_tasks SET state = 'done', result = ?, tool = ?, failed = ?, attempts = ?, updated_at = ?, version = version + 1 WHERE task_id = ? AND state = 'open' AND version = ?"),
		deleteTask:              bind("DELETE FROM private_tasks WHERE task_id = ? AND state = ? AND version = ?"),
	}
}
