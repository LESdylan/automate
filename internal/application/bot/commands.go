package bot

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	app "github.com/LESdylan/automate/internal/application"
	"github.com/LESdylan/automate/internal/application/notify"
	"github.com/LESdylan/automate/internal/application/sourcediscovery"
	"github.com/LESdylan/automate/internal/application/tick"
	"github.com/LESdylan/automate/internal/domain/applications"
	"github.com/LESdylan/automate/internal/domain/candidates"
	"github.com/LESdylan/automate/internal/domain/jobs"
	"github.com/LESdylan/automate/internal/domain/sources"
	"github.com/LESdylan/automate/internal/infrastructure/telegram"
	rg "github.com/LESdylan/automate/pkg/resourcegovernor"
)

const helpText = `JobRadar42 commands
/start - show this list
/help - show this list
/latest - the 5 most recent matches
/top - the 5 highest scoring matches
/saved - saved jobs
/applied - applied jobs
/preferences - current preferences, read-only
/keys - read or change search keys
/prep &lt;job id&gt; - queue a preparation draft (admin)
/companies - tracked companies
/addcompany &lt;url or provider token&gt; [name] - track a board (admin)
/removecompany &lt;provider&gt; &lt;token&gt; - stop tracking a board (admin)
/suggest &lt;url or provider:token&gt; - submit a source candidate
/approve &lt;source id&gt; - activate a validated candidate (admin)
/reject &lt;source id&gt; [reason] - reject a candidate (admin)
/sources - per-source state, last success, next attempt, failures
/stats - job, match, notification and application counts
/health - last tick, mode and open breakers (admin)
/budget - per-resource usage (admin)
/pause [reason] - stop collection (admin)
/resume - resume collection (admin)`

const (
	closestLimit = 3
	baselineNote = "The first sync is a silent baseline. Send /top afterwards to see what it found."
	addUsage     = "Usage: /addcompany &lt;url or provider token&gt; [name]"
	removeUsage  = "Usage: /removecompany &lt;provider&gt; &lt;token&gt;"
	suggestUsage = "Usage: /suggest &lt;url or provider:token&gt;"
	approveUsage = "Usage: /approve &lt;source id&gt;"
	rejectUsage  = "Usage: /reject &lt;source id&gt; [reason]"
	rejected     = "Rejected: "
	noDiscovery  = "Source discovery is not configured."
	ruleText     = ". Providers: greenhouse, lever, ashby, workable, himalayas. Token: 1-64 characters from A-Z, a-z, 0-9, _ or -."
)

func (s *Step) command(ctx context.Context, run *tick.Run, user string, update app.Update) error {
	trimmed := strings.TrimSpace(update.Text)
	fields := strings.Fields(trimmed)
	if s.isAdmin(update) && !strings.HasPrefix(trimmed, "/") && len(fields) == 1 && strings.Contains(trimmed, "://") {
		if _, _, err := sourcediscovery.Recognize(trimmed); err == nil {
			text, err := s.dispatch(ctx, "addcompany", request{update: update, user: user, args: []string{trimmed}})
			if err != nil {
				return err
			}
			return s.reply(ctx, run, update.ChatID, text)
		}
	}
	name := strings.ToLower(strings.TrimPrefix(fields[0], "/"))
	if at := strings.IndexByte(name, '@'); at >= 0 {
		name = name[:at]
	}
	var keyboard [][]app.Button
	text, err := s.dispatch(ctx, name, request{update: update, user: user, args: fields[1:], keyboard: &keyboard})
	if err != nil {
		return err
	}
	return s.replyWith(ctx, run, update.ChatID, text, keyboard)
}

func (s *Step) dispatch(ctx context.Context, name string, r request) (string, error) {
	spec, known := commandTable()[name]
	switch {
	case !known:
		return helpText, nil
	case spec.discovery && s.deps.Discovery == nil:
		return noDiscovery, nil
	case !s.permits(spec.role, r.update):
		return adminOnly, nil
	case spec.tasks && s.deps.Tasks == nil:
		return noDrafts, nil
	case spec.profile && r.user == "":
		return noProfile, nil
	default:
		return spec.run(s, ctx, r)
	}
}

func (s *Step) help(context.Context, request) (string, error) { return helpText, nil }

type openMatch struct {
	match    candidates.JobMatch
	job      jobs.Job
	postedAt time.Time
}

func (s *Step) matchList(ctx context.Context, r request, title string, byScore bool) (string, error) {
	user := r.user
	threshold, err := s.loadUserThreshold(ctx, user)
	if err != nil {
		return "", err
	}
	list, _, err := collect(ctx, s.cfg.ScanLimit, func(ctx context.Context, size int, cursor string) (app.Page[candidates.JobMatch], error) {
		return s.deps.Matches.ListMatches(ctx, user, size, cursor)
	})
	if err != nil {
		return "", fmt.Errorf("list matches: %w", err)
	}
	if byScore {
		slices.SortStableFunc(list, func(a, b candidates.JobMatch) int { return cmp.Compare(b.Score, a.Score) })
	}
	now := s.deps.Clock.Now()
	reaches := func(m candidates.JobMatch) bool { return !m.Rejected && m.Score >= float64(threshold) }
	kept, err := s.openMatches(ctx, list, reaches, s.cfg.ListLimit, now)
	if err != nil {
		return "", err
	}
	if len(kept) == 0 {
		return s.closestMatches(ctx, list, threshold, now)
	}
	if !byScore {
		slices.SortStableFunc(kept, func(a, b openMatch) int { return b.postedAt.Compare(a.postedAt) })
	}
	var b strings.Builder
	b.WriteString(title)
	for i, item := range kept {
		fmt.Fprintf(&b, "\n%d. %s", i+1, matchLine(item, now))
	}
	if buttons := s.draftButtons(r, kept); len(buttons) > 0 {
		*r.keyboard = buttons
		b.WriteString("\n" + draftHint)
	}
	return b.String(), nil
}

func matchLine(item openMatch, now time.Time) string {
	line := formatJobLine(item.job, strconv.FormatFloat(item.match.Score, 'f', -1, 64)+"/100 ")
	if age := notify.Age(item.postedAt, now); age != "" {
		line += ", posted " + age
	}
	return line
}

func (s *Step) closestMatches(ctx context.Context, list []candidates.JobMatch, threshold int, now time.Time) (string, error) {
	byScore := slices.Clone(list)
	slices.SortStableFunc(byScore, func(a, b candidates.JobMatch) int { return cmp.Compare(b.Score, a.Score) })
	closest, err := s.openMatches(ctx, byScore, func(candidates.JobMatch) bool { return true }, closestLimit, now)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	b.WriteString("No open matches above your threshold.")
	if len(closest) > 0 {
		b.WriteString("\nClosest open jobs:")
	}
	for i, item := range closest {
		fmt.Fprintf(&b, "\n%d. %s\n   %s", i+1, matchLine(item, now), heldBack(item.match, threshold))
	}
	return b.String(), nil
}

func heldBack(match candidates.JobMatch, threshold int) string {
	var unfit []string
	for dimension, verdict := range match.Verdicts {
		if verdict.Result == candidates.Incompatible {
			unfit = append(unfit, strings.ReplaceAll(dimension, "_", " "))
		}
	}
	if len(unfit) == 0 {
		return "score is below your threshold of " + strconv.Itoa(threshold)
	}
	slices.Sort(unfit)
	return "does not fit: " + escape(strings.Join(unfit, ", "))
}

func (s *Step) loadUserThreshold(ctx context.Context, user string) (int, error) {
	prefs, err := s.deps.Matches.GetPreferences(ctx, user)
	if errors.Is(err, app.ErrNotFound) {
		return s.cfg.NotifyThreshold, nil
	}
	if err != nil {
		return 0, fmt.Errorf("load preferences: %w", err)
	}
	return prefs.NotifyThreshold(s.cfg.NotifyThreshold), nil
}

func (s *Step) openMatches(ctx context.Context, list []candidates.JobMatch, wanted func(candidates.JobMatch) bool, limit int, now time.Time) ([]openMatch, error) {
	maxLoads := 3 * limit
	loads := 0
	kept := make([]openMatch, 0, limit)
	for _, match := range list {
		if !wanted(match) {
			continue
		}
		if loads >= maxLoads || len(kept) == limit {
			break
		}
		loads++
		job, err := s.deps.Jobs.GetJob(ctx, match.JobID)
		if errors.Is(err, app.ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("load job %s: %w", match.JobID, err)
		}
		if job.Status != jobs.Active || !job.PostedWithin(now, s.cfg.MaxPostingAgeDays) {
			continue
		}
		kept = append(kept, openMatch{match: match, job: job, postedAt: job.PostedAt()})
	}
	return kept, nil
}

func (s *Step) applicationList(ctx context.Context, user, title string, state applications.State) (string, error) {
	list, _, err := collect(ctx, s.cfg.ScanLimit, func(ctx context.Context, size int, cursor string) (app.Page[applications.Application], error) {
		return s.deps.Applications.ListApplications(ctx, user, size, cursor)
	})
	if err != nil {
		return "", fmt.Errorf("list applications: %w", err)
	}
	var b strings.Builder
	b.WriteString(title)
	shown := 0
	for _, entry := range list {
		if entry.State != state || shown == s.cfg.ListLimit {
			continue
		}
		line, err := s.jobLine(ctx, entry.JobID, "")
		if err != nil {
			return "", err
		}
		shown++
		fmt.Fprintf(&b, "\n%d. %s", shown, line)
	}
	if shown == 0 {
		return "No " + strings.ToLower(title) + ".", nil
	}
	return b.String(), nil
}

func (s *Step) jobLine(ctx context.Context, jobID, prefix string) (string, error) {
	job, err := s.deps.Jobs.GetJob(ctx, jobID)
	if errors.Is(err, app.ErrNotFound) {
		return prefix + escape(jobID), nil
	}
	if err != nil {
		return "", fmt.Errorf("load job %s: %w", jobID, err)
	}
	return formatJobLine(job, prefix), nil
}

func formatJobLine(job jobs.Job, prefix string) string {
	title := deref(job.Title)
	if title == "" {
		title = "untitled"
	}
	shown := escape(clip(title, 80))
	if target := notify.ApplyURL(job); target != "" {
		shown = telegram.Link(target, clip(title, 80))
	}
	return prefix + shown + " - " + escape(clip(job.CompanyName, 60)) + " (" + escape(job.JobID) + ")"
}

func (s *Step) preferences(ctx context.Context, r request) (string, error) {
	prefs, err := s.deps.Matches.GetPreferences(ctx, r.user)
	if errors.Is(err, app.ErrNotFound) {
		return "No preferences are stored.", nil
	}
	if err != nil {
		return "", fmt.Errorf("load preferences: %w", err)
	}
	alerts := "disabled"
	if prefs.AlertsEnabled {
		alerts = "enabled"
	}
	relocation := "not accepted"
	if prefs.AcceptsRelocation {
		relocation = "accepted"
	}
	weights := make([]string, 0, len(prefs.Weights))
	for _, name := range slices.Sorted(maps.Keys(prefs.Weights)) {
		weights = append(weights, escape(name)+"="+strconv.FormatFloat(prefs.Weights[name], 'f', -1, 64))
	}
	if len(weights) == 0 {
		weights = append(weights, "none")
	}
	return "Preferences" +
		"\nAlerts: " + alerts +
		"\nThreshold: " + strconv.FormatFloat(prefs.Threshold, 'f', -1, 64) +
		"\nRelocation: " + relocation +
		"\nCompanies: " + joined(prefs.CompanyIDs) +
		"\nExcluded companies: " + joined(prefs.ExcludedCompanyIDs) +
		"\nExcluded title keywords: " + joined(prefs.ExcludedTitleKeywords) +
		"\nLocations: " + optional(prefs.Locations) +
		"\nRemote policies: " + optional(prefs.RemotePolicies) +
		"\nEmployment types: " + optional(prefs.EmploymentTypes) +
		"\nHard dimensions: " + joined(prefs.HardDimensions) +
		"\nWeights: " + strings.Join(weights, ", "), nil
}

func (s *Step) companies(ctx context.Context, _ request) (string, error) {
	list, _, err := collect(ctx, s.cfg.ScanLimit, s.deps.Sources.ListSources)
	if err != nil {
		return "", fmt.Errorf("list sources: %w", err)
	}
	var b strings.Builder
	b.WriteString("Tracked companies")
	shown := 0
	for _, source := range list {
		if !source.Enabled || source.State == sources.Disabled {
			continue
		}
		shown++
		fmt.Fprintf(&b, "\n%s (%s)", escape(clip(source.CompanyName, 80)), escape(source.SourceID))
	}
	if shown == 0 {
		return "No companies tracked.", nil
	}
	return b.String(), nil
}

func (s *Step) sourceList(ctx context.Context, r request) (string, error) {
	list, _, err := collect(ctx, s.cfg.ScanLimit, s.deps.Sources.ListSources)
	if err != nil {
		return "", fmt.Errorf("list sources: %w", err)
	}
	admin := s.isAdmin(r.update)
	var b strings.Builder
	b.WriteString("Sources")
	shown := 0
	for _, source := range list {
		if source.State.IsCandidate() {
			if !admin || source.State == sources.Rejected {
				continue
			}
			shown++
			fmt.Fprintf(&b, "\n%s\n  candidate: %s", escape(source.SourceID), escape(string(source.State)))
			continue
		}
		shown++
		baseline := "pending"
		if source.BaselineComplete {
			baseline = "complete"
		}
		fmt.Fprintf(&b, "\n%s\n  state: %s\n  baseline: %s\n  last success: %s\n  next attempt: %s\n  failures: %d",
			escape(source.SourceID), escape(string(source.State)), baseline,
			instant(source.LastSuccessfulAt), instant(source.NextScheduledAt), source.FailureCount)
	}
	if shown == 0 {
		return "No sources.", nil
	}
	return b.String(), nil
}

func (s *Step) suggest(ctx context.Context, r request) (string, error) {
	if len(r.args) < 1 {
		return suggestUsage, nil
	}
	proposal, err := s.deps.Discovery.Propose(ctx, r.args[0])
	if err != nil {
		return "", fmt.Errorf("suggest candidate: %w", err)
	}
	switch proposal.Outcome {
	case sourcediscovery.OutcomePending:
		return "Submitted " + escape(proposal.SourceID) + ". It is pending validation.", nil
	case sourcediscovery.OutcomeDuplicate:
		return escape(proposal.SourceID) + " is already known (" + escape(string(proposal.State)) + ").", nil
	case sourcediscovery.OutcomeRefused:
		return "Refused: " + escape(proposal.Reason), nil
	default:
		return rejected + escape(proposal.Reason), nil
	}
}

func (s *Step) approve(ctx context.Context, r request) (string, error) {
	if len(r.args) < 1 {
		return approveUsage, nil
	}
	proposal, err := s.deps.Discovery.Approve(ctx, r.args[0], actorOf(r.update))
	if err != nil {
		return "", fmt.Errorf("approve candidate: %w", err)
	}
	switch proposal.Outcome {
	case sourcediscovery.OutcomeActivated:
		return "Activated " + escape(proposal.SourceID) + ". " + baselineNote, nil
	case sourcediscovery.OutcomeDuplicate:
		return escape(proposal.SourceID) + " is already active.", nil
	case sourcediscovery.OutcomeRefused:
		return "Refused: " + escape(proposal.Reason), nil
	default:
		return "Cannot approve: " + escape(proposal.Reason), nil
	}
}

func (s *Step) rejectCandidate(ctx context.Context, r request) (string, error) {
	if len(r.args) < 1 {
		return rejectUsage, nil
	}
	reason := clip(strings.Join(r.args[1:], " "), s.cfg.ArgumentLimit)
	proposal, err := s.deps.Discovery.Reject(ctx, r.args[0], actorOf(r.update), reason)
	if err != nil {
		return "", fmt.Errorf("reject candidate: %w", err)
	}
	switch proposal.Outcome {
	case sourcediscovery.OutcomeRejected:
		return "Rejected " + escape(proposal.SourceID) + ".", nil
	case sourcediscovery.OutcomeDuplicate:
		return escape(proposal.SourceID) + " is already rejected.", nil
	default:
		return "Cannot reject: " + escape(proposal.Reason), nil
	}
}

func (s *Step) stats(ctx context.Context, r request) (string, error) {
	jobCount, jobsTruncated, err := s.countJobs(ctx)
	if err != nil {
		return "", err
	}
	matches, matchesTruncated, err := collect(ctx, s.cfg.ScanLimit, func(ctx context.Context, size int, cursor string) (app.Page[candidates.JobMatch], error) {
		return s.deps.Matches.ListMatches(ctx, r.user, size, cursor)
	})
	if err != nil {
		return "", fmt.Errorf("list matches: %w", err)
	}
	var notifications int64
	for _, match := range matches {
		if match.Notification != nil {
			notifications++
		}
	}
	apps, appsTruncated, err := collect(ctx, s.cfg.ScanLimit, func(ctx context.Context, size int, cursor string) (app.Page[applications.Application], error) {
		return s.deps.Applications.ListApplications(ctx, r.user, size, cursor)
	})
	if err != nil {
		return "", fmt.Errorf("list applications: %w", err)
	}
	return "Stats" +
		"\njobs: " + counted(jobCount, jobsTruncated) +
		"\nmatches: " + counted(int64(len(matches)), matchesTruncated) +
		"\nnotifications: " + counted(notifications, matchesTruncated) +
		"\napplications: " + counted(int64(len(apps)), appsTruncated), nil
}

func (s *Step) countJobs(ctx context.Context) (int64, bool, error) {
	list, truncated, err := collect(ctx, s.cfg.ScanLimit, s.deps.Sources.ListSources)
	if err != nil {
		return 0, false, fmt.Errorf("list sources: %w", err)
	}
	seen := make(map[string]bool)
	scanned := 0
	for _, source := range list {
		members, more, err := collect(ctx, s.cfg.ScanLimit-scanned, func(ctx context.Context, size int, cursor string) (app.Page[sources.Membership], error) {
			return s.deps.Jobs.ListMemberships(ctx, source.SourceID, size, cursor)
		})
		if err != nil {
			return 0, false, fmt.Errorf("list memberships: %w", err)
		}
		for _, member := range members {
			if member.State == "active" {
				seen[member.JobID] = true
			}
		}
		scanned += len(members)
		truncated = truncated || more
		if scanned >= s.cfg.ScanLimit {
			break
		}
	}
	return int64(len(seen)), truncated, nil
}

func (s *Step) health(ctx context.Context, _ request) (string, error) {
	mode, paused, err := s.healthMode(ctx)
	if err != nil {
		return "", err
	}
	last, err := s.lastHeartbeat(ctx)
	if err != nil {
		return "", err
	}
	open, err := s.openBreakers(ctx)
	if err != nil {
		return "", err
	}
	return "Health\nmode: " + string(mode) + "\npaused: " + strconv.FormatBool(paused) +
		"\nlast tick: " + last + "\nbreaker open: " + joined(open), nil
}

func (s *Step) healthMode(ctx context.Context) (rg.OperatingMode, bool, error) {
	mode, err := s.deps.Governor.GetOperatingMode(ctx)
	if err != nil {
		return "", false, fmt.Errorf("read mode: %w", err)
	}
	pause, err := s.deps.Governor.PauseState(ctx)
	if err != nil {
		return "", false, fmt.Errorf("read pause: %w", err)
	}
	state, err := s.deps.State.GetState(ctx)
	if err != nil && !errors.Is(err, app.ErrNotFound) {
		return "", false, fmt.Errorf("read system state: %w", err)
	}
	paused := pause.Paused || state.Paused || state.ManualPause
	if paused {
		mode = rg.Paused
	}
	return mode, paused, nil
}

func (s *Step) lastHeartbeat(ctx context.Context) (string, error) {
	cursor, err := s.deps.State.GetCursor(ctx, "heartbeat")
	if err != nil && !errors.Is(err, app.ErrNotFound) {
		return "", fmt.Errorf("read heartbeat: %w", err)
	}
	if cursor.After != nil {
		if at, parseErr := time.Parse(time.RFC3339Nano, *cursor.After); parseErr == nil {
			return stamp(at), nil
		}
	}
	return "not stated", nil
}

func (s *Step) openBreakers(ctx context.Context) ([]string, error) {
	list, _, err := collect(ctx, s.cfg.ScanLimit, s.deps.Sources.ListSources)
	if err != nil {
		return nil, fmt.Errorf("list sources: %w", err)
	}
	var open []string
	for _, source := range list {
		if source.State == sources.Open || source.State == sources.HalfOpen {
			open = append(open, source.SourceID)
		}
	}
	return open, nil
}

func (s *Step) budget(ctx context.Context, _ request) (string, error) {
	usage, err := s.deps.Usage.GetUsage(ctx)
	if err != nil {
		return "", fmt.Errorf("read usage: %w", err)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Budget\nmode: %s", escape(string(usage.Mode)))
	for _, name := range slices.Sorted(maps.Keys(usage.Limits)) {
		limit := usage.Limits[name]
		percent := "n/a"
		if limit > 0 {
			percent = strconv.FormatFloat(100*float64(usage.Used[name])/float64(limit), 'f', 1, 64) + "%"
		}
		fmt.Fprintf(&b, "\n%s: used %d, claimed %d, limit %d, %s", escape(name), usage.Used[name], usage.Claimed[name], limit, percent)
	}
	return b.String(), nil
}

func (s *Step) pause(ctx context.Context, r request) (string, error) {
	reason := clip(strings.Join(r.args, " "), s.cfg.ArgumentLimit)
	if strings.TrimSpace(reason) == "" {
		reason = "paused from Telegram"
	}
	if err := s.deps.Control.Pause(ctx, reason, actorOf(r.update)); err != nil {
		return "Pause failed: " + escape(clip(err.Error(), 200)), nil
	}
	return "Paused: " + escape(reason), nil
}

func (s *Step) resume(ctx context.Context, r request) (string, error) {
	if err := s.deps.Control.Resume(ctx, actorOf(r.update)); err != nil {
		return "Resume failed: " + escape(clip(err.Error(), 200)), nil
	}
	return "Resumed.", nil
}

func (s *Step) addCompany(ctx context.Context, r request) (string, error) {
	provider, token, host, name, ok := s.parseCompanyArgs(r.args)
	if !ok {
		return addUsage, nil
	}
	id, err := sources.NewID(provider, token)
	if err != nil {
		return rejected + escape(err.Error()) + ruleText, nil
	}
	companyID := "co-" + strings.ToLower(token)
	if err := s.ensureCompany(ctx, companyID, name); err != nil {
		return "", err
	}
	if existing, err := s.deps.Sources.GetSource(ctx, id); err == nil {
		return s.handleExistingSource(ctx, existing, id)
	} else if !errors.Is(err, app.ErrNotFound) {
		return "", fmt.Errorf("load source %s: %w", id, err)
	}
	source := sources.Source{
		SourceID: id, CompanyID: companyID, CompanyName: name, Provider: provider, Token: token,
		Host: host, Enabled: true, Priority: sources.Normal, State: sources.Active,
	}
	if err := s.deps.Sources.PutSource(ctx, source, 0); err != nil {
		return "", fmt.Errorf("create source %s: %w", id, err)
	}
	return "Tracking " + escape(id) + " (" + escape(name) + "). " + baselineNote, nil
}

func (s *Step) parseCompanyArgs(args []string) (sources.Provider, string, string, string, bool) {
	if len(args) == 0 {
		return "", "", "", "", false
	}
	var provider sources.Provider
	var token, host, name string
	if p, t, h, err := sourcediscovery.RecognizeWithHost(args[0]); err == nil {
		provider, token, host = p, t, h
		name = token
		if len(args) > 1 {
			name = strings.Join(args[1:], " ")
		}
	} else {
		if len(args) < 2 {
			return "", "", "", "", false
		}
		provider = sources.Provider(strings.ToLower(args[0]))
		token = args[1]
		name = token
		if provider == sources.Himalayas {
			name = "Himalayas"
		}
		if len(args) > 2 {
			name = strings.Join(args[2:], " ")
		}
	}
	if host == "" {
		host = s.cfg.Hosts[provider]
	}
	return provider, token, host, clip(name, s.cfg.ArgumentLimit), true
}

func (s *Step) ensureCompany(ctx context.Context, companyID, name string) error {
	if _, err := s.deps.Sources.GetCompany(ctx, companyID); errors.Is(err, app.ErrNotFound) {
		if err := s.deps.Sources.PutCompany(ctx, sources.Company{CompanyID: companyID, Name: name}, 0); err != nil {
			return fmt.Errorf("create company %s: %w", companyID, err)
		}
	} else if err != nil {
		return fmt.Errorf("load company %s: %w", companyID, err)
	}
	return nil
}

func (s *Step) handleExistingSource(ctx context.Context, existing sources.Source, id string) (string, error) {
	if !existing.Enabled && existing.State == sources.Disabled {
		now := s.deps.Clock.Now()
		existing.Enabled = true
		existing.State = sources.Active
		existing.NextScheduledAt = &now
		if err := s.deps.Sources.PutSource(ctx, existing, existing.Version); err != nil {
			return "", fmt.Errorf("enable source %s: %w", id, err)
		}
		return "Tracking " + escape(id) + " again.", nil
	}
	return escape(id) + " is already tracked.", nil
}

func (s *Step) removeCompany(ctx context.Context, r request) (string, error) {
	if len(r.args) < 2 {
		return removeUsage, nil
	}
	id, err := sources.NewID(sources.Provider(r.args[0]), r.args[1])
	if err != nil {
		return rejected + escape(err.Error()) + ruleText, nil
	}
	source, err := s.deps.Sources.GetSource(ctx, id)
	if errors.Is(err, app.ErrNotFound) {
		return escape(id) + " is not tracked.", nil
	}
	if err != nil {
		return "", fmt.Errorf("load source %s: %w", id, err)
	}
	if !source.Enabled && source.State == sources.Disabled {
		return escape(id) + " is already disabled.", nil
	}
	source.Enabled, source.State, source.NextScheduledAt = false, sources.Disabled, nil
	if err := s.deps.Sources.PutSource(ctx, source, source.Version); err != nil {
		return "", fmt.Errorf("disable source %s: %w", id, err)
	}
	return "Disabled " + escape(id) + ". History is kept.", nil
}
