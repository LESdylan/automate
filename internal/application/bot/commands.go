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

	app "github.com/univers42/jobRadar42/internal/application"
	"github.com/univers42/jobRadar42/internal/application/sourcediscovery"
	"github.com/univers42/jobRadar42/internal/application/tick"
	"github.com/univers42/jobRadar42/internal/domain/applications"
	"github.com/univers42/jobRadar42/internal/domain/candidates"
	"github.com/univers42/jobRadar42/internal/domain/sources"
	rg "github.com/univers42/jobRadar42/pkg/resourcegovernor"
)

const helpText = `JobRadar42 commands
/start - show this list
/help - show this list
/latest - the 5 most recent matches
/top - the 5 highest scoring matches
/saved - saved jobs
/applied - applied jobs
/preferences - current preferences, read-only
/companies - tracked companies
/addcompany <provider> <token> [name] - track a board
/removecompany <provider> <token> - stop tracking a board
/suggest <url or provider:token> - submit a source candidate
/approve <source id> - activate a validated candidate (admin)
/reject <source id> [reason] - reject a candidate (admin)
/sources - per-source state, last success, next attempt, failures
/stats - job, match, notification and application counts
/health - last tick, mode and open breakers
/budget - per-resource usage
/pause [reason] - stop collection
/resume - resume collection`

const (
	addUsage     = "Usage: /addcompany <provider> <token> [name]"
	removeUsage  = "Usage: /removecompany <provider> <token>"
	suggestUsage = "Usage: /suggest <url or provider:token>"
	approveUsage = "Usage: /approve <source id>"
	rejectUsage  = "Usage: /reject <source id> [reason]"
	rejected     = "Rejected: "
	adminOnly    = "Only admins can manage source candidates."
	noDiscovery  = "Source discovery is not configured."
	ruleText     = ". Providers: greenhouse, lever, ashby. Token: 1-64 characters from A-Z, a-z, 0-9, _ or -."
)

func (s *Step) command(ctx context.Context, run *tick.Run, update app.Update) error {
	fields := strings.Fields(update.Text)
	name := strings.ToLower(strings.TrimPrefix(fields[0], "/"))
	if at := strings.IndexByte(name, '@'); at >= 0 {
		name = name[:at]
	}
	text, err := s.dispatch(ctx, update, name, fields[1:])
	if err != nil {
		return err
	}
	return s.reply(ctx, run, update.ChatID, text)
}

func (s *Step) dispatch(ctx context.Context, update app.Update, name string, args []string) (string, error) {
	switch name {
	case "start", "help":
		return helpText, nil
	case "latest":
		return s.matchList(ctx, update, "Latest matches", false)
	case "top":
		return s.matchList(ctx, update, "Top matches", true)
	case "saved":
		return s.applicationList(ctx, update, "Saved jobs", applications.Saved)
	case "applied":
		return s.applicationList(ctx, update, "Applied jobs", applications.Applied)
	case "preferences":
		return s.preferences(ctx, update)
	case "companies":
		return s.companies(ctx)
	case "addcompany":
		return s.addCompany(ctx, args)
	case "removecompany":
		return s.removeCompany(ctx, args)
	case "suggest":
		return s.suggest(ctx, args)
	case "approve":
		return s.approve(ctx, update, args)
	case "reject":
		return s.rejectCandidate(ctx, update, args)
	case "sources":
		return s.sourceList(ctx, update)
	case "stats":
		return s.stats(ctx, update)
	case "health":
		return s.health(ctx)
	case "budget":
		return s.budget(ctx)
	case "pause":
		return s.pause(ctx, update, args)
	case "resume":
		return s.resume(ctx, update)
	default:
		return helpText, nil
	}
}

func (s *Step) matchList(ctx context.Context, update app.Update, title string, byScore bool) (string, error) {
	user, err := s.user(ctx, update)
	if err != nil || user == "" {
		return noProfile, err
	}
	limit := s.cfg.ListLimit
	if byScore {
		limit = s.cfg.ScanLimit
	}
	list, _, err := collect(ctx, limit, func(ctx context.Context, size int, cursor string) (app.Page[candidates.JobMatch], error) {
		return s.deps.Matches.ListMatches(ctx, user, size, cursor)
	})
	if err != nil {
		return "", fmt.Errorf("list matches: %w", err)
	}
	if len(list) == 0 {
		return "No matches yet.", nil
	}
	if byScore {
		slices.SortStableFunc(list, func(a, b candidates.JobMatch) int { return cmp.Compare(b.Score, a.Score) })
	}
	var b strings.Builder
	b.WriteString(title)
	for i, match := range list {
		if i == s.cfg.ListLimit {
			break
		}
		line, err := s.jobLine(ctx, match.JobID, strconv.FormatFloat(match.Score, 'f', -1, 64)+"/100 ")
		if err != nil {
			return "", err
		}
		fmt.Fprintf(&b, "\n%d. %s", i+1, line)
	}
	return b.String(), nil
}

func (s *Step) applicationList(ctx context.Context, update app.Update, title string, state applications.State) (string, error) {
	user, err := s.user(ctx, update)
	if err != nil || user == "" {
		return noProfile, err
	}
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
	title := deref(job.Title)
	if title == "" {
		title = "untitled"
	}
	return prefix + escape(clip(title, 80)) + " - " + escape(clip(job.CompanyName, 60)) + " (" + escape(jobID) + ")", nil
}

func (s *Step) preferences(ctx context.Context, update app.Update) (string, error) {
	user, err := s.user(ctx, update)
	if err != nil || user == "" {
		return noProfile, err
	}
	prefs, err := s.deps.Matches.GetPreferences(ctx, user)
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

func (s *Step) companies(ctx context.Context) (string, error) {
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

func (s *Step) sourceList(ctx context.Context, update app.Update) (string, error) {
	list, _, err := collect(ctx, s.cfg.ScanLimit, s.deps.Sources.ListSources)
	if err != nil {
		return "", fmt.Errorf("list sources: %w", err)
	}
	admin := s.isAdmin(update)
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

func (s *Step) suggest(ctx context.Context, args []string) (string, error) {
	if s.deps.Discovery == nil {
		return noDiscovery, nil
	}
	if len(args) < 1 {
		return suggestUsage, nil
	}
	proposal, err := s.deps.Discovery.Propose(ctx, args[0])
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

func (s *Step) approve(ctx context.Context, update app.Update, args []string) (string, error) {
	if s.deps.Discovery == nil {
		return noDiscovery, nil
	}
	if !s.isAdmin(update) {
		return adminOnly, nil
	}
	if len(args) < 1 {
		return approveUsage, nil
	}
	proposal, err := s.deps.Discovery.Approve(ctx, args[0], actorOf(update))
	if err != nil {
		return "", fmt.Errorf("approve candidate: %w", err)
	}
	switch proposal.Outcome {
	case sourcediscovery.OutcomeActivated:
		return "Activated " + escape(proposal.SourceID) + ". The first sync is a silent baseline.", nil
	case sourcediscovery.OutcomeDuplicate:
		return escape(proposal.SourceID) + " is already active.", nil
	case sourcediscovery.OutcomeRefused:
		return "Refused: " + escape(proposal.Reason), nil
	default:
		return "Cannot approve: " + escape(proposal.Reason), nil
	}
}

func (s *Step) rejectCandidate(ctx context.Context, update app.Update, args []string) (string, error) {
	if s.deps.Discovery == nil {
		return noDiscovery, nil
	}
	if !s.isAdmin(update) {
		return adminOnly, nil
	}
	if len(args) < 1 {
		return rejectUsage, nil
	}
	reason := clip(strings.Join(args[1:], " "), s.cfg.ArgumentLimit)
	proposal, err := s.deps.Discovery.Reject(ctx, args[0], actorOf(update), reason)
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

func (s *Step) stats(ctx context.Context, update app.Update) (string, error) {
	user, err := s.user(ctx, update)
	if err != nil || user == "" {
		return noProfile, err
	}
	jobCount, jobsTruncated, err := s.countJobs(ctx)
	if err != nil {
		return "", err
	}
	matches, matchesTruncated, err := collect(ctx, s.cfg.ScanLimit, func(ctx context.Context, size int, cursor string) (app.Page[candidates.JobMatch], error) {
		return s.deps.Matches.ListMatches(ctx, user, size, cursor)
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
		return s.deps.Applications.ListApplications(ctx, user, size, cursor)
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

func (s *Step) health(ctx context.Context) (string, error) {
	mode, err := s.deps.Governor.GetOperatingMode(ctx)
	if err != nil {
		return "", fmt.Errorf("read mode: %w", err)
	}
	pause, err := s.deps.Governor.PauseState(ctx)
	if err != nil {
		return "", fmt.Errorf("read pause: %w", err)
	}
	state, err := s.deps.State.GetState(ctx)
	if err != nil && !errors.Is(err, app.ErrNotFound) {
		return "", fmt.Errorf("read system state: %w", err)
	}
	paused := pause.Paused || state.Paused || state.ManualPause
	if paused {
		mode = rg.Paused
	}
	last := "not stated"
	cursor, err := s.deps.State.GetCursor(ctx, "heartbeat")
	if err != nil && !errors.Is(err, app.ErrNotFound) {
		return "", fmt.Errorf("read heartbeat: %w", err)
	}
	if cursor.After != nil {
		if at, parseErr := time.Parse(time.RFC3339Nano, *cursor.After); parseErr == nil {
			last = stamp(at)
		}
	}
	list, _, err := collect(ctx, s.cfg.ScanLimit, s.deps.Sources.ListSources)
	if err != nil {
		return "", fmt.Errorf("list sources: %w", err)
	}
	var open []string
	for _, source := range list {
		if source.State == sources.Open || source.State == sources.HalfOpen {
			open = append(open, source.SourceID)
		}
	}
	return "Health\nmode: " + string(mode) + "\npaused: " + strconv.FormatBool(paused) +
		"\nlast tick: " + last + "\nbreaker open: " + joined(open), nil
}

func (s *Step) budget(ctx context.Context) (string, error) {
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

func (s *Step) pause(ctx context.Context, update app.Update, args []string) (string, error) {
	reason := clip(strings.Join(args, " "), s.cfg.ArgumentLimit)
	if strings.TrimSpace(reason) == "" {
		reason = "paused from Telegram"
	}
	if err := s.deps.Control.Pause(ctx, reason, actorOf(update)); err != nil {
		return "Pause failed: " + escape(clip(err.Error(), 200)), nil
	}
	return "Paused: " + escape(reason), nil
}

func (s *Step) resume(ctx context.Context, update app.Update) (string, error) {
	if err := s.deps.Control.Resume(ctx, actorOf(update)); err != nil {
		return "Resume failed: " + escape(clip(err.Error(), 200)), nil
	}
	return "Resumed.", nil
}

func (s *Step) addCompany(ctx context.Context, args []string) (string, error) {
	if len(args) < 2 {
		return addUsage, nil
	}
	id, err := sources.NewID(sources.Provider(args[0]), args[1])
	if err != nil {
		return rejected + escape(err.Error()) + ruleText, nil
	}
	name := args[1]
	if len(args) > 2 {
		name = strings.Join(args[2:], " ")
	}
	name = clip(name, s.cfg.ArgumentLimit)
	companyID := "co-" + strings.ToLower(args[1])
	if _, err := s.deps.Sources.GetCompany(ctx, companyID); errors.Is(err, app.ErrNotFound) {
		if err := s.deps.Sources.PutCompany(ctx, sources.Company{CompanyID: companyID, Name: name}, 0); err != nil {
			return "", fmt.Errorf("create company %s: %w", companyID, err)
		}
	} else if err != nil {
		return "", fmt.Errorf("load company %s: %w", companyID, err)
	}
	if _, err := s.deps.Sources.GetSource(ctx, id); err == nil {
		return escape(id) + " is already tracked.", nil
	} else if !errors.Is(err, app.ErrNotFound) {
		return "", fmt.Errorf("load source %s: %w", id, err)
	}
	provider := sources.Provider(strings.ToLower(args[0]))
	source := sources.Source{
		SourceID: id, CompanyID: companyID, CompanyName: name, Provider: provider, Token: args[1],
		Host: s.cfg.Hosts[provider], Enabled: true, Priority: sources.Normal, State: sources.Active,
	}
	if err := s.deps.Sources.PutSource(ctx, source, 0); err != nil {
		return "", fmt.Errorf("create source %s: %w", id, err)
	}
	return "Tracking " + escape(id) + " (" + escape(name) + "). The first sync is a silent baseline.", nil
}

func (s *Step) removeCompany(ctx context.Context, args []string) (string, error) {
	if len(args) < 2 {
		return removeUsage, nil
	}
	id, err := sources.NewID(sources.Provider(args[0]), args[1])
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
