package bot

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	app "github.com/LESdylan/automate/internal/application"
	"github.com/LESdylan/automate/internal/domain/applications"
	"github.com/LESdylan/automate/internal/domain/candidates"
)

const (
	maxCallbackBytes = 64
	alreadyRecorded  = "Already recorded."
)

func (s *Step) callback(ctx context.Context, user string, update app.Update) error {
	action, jobID, ok := parseCallback(update.Callback)
	spec, known := callbackTable()[action]
	if !ok || !known {
		return s.acknowledge(ctx, update.CallbackID, "")
	}
	if !s.permits(spec.role, update) {
		return s.acknowledge(ctx, update.CallbackID, adminOnly)
	}
	if user == "" {
		return s.acknowledge(ctx, update.CallbackID, noProfile)
	}
	text, err := spec.run(s, ctx, user, jobID, action, update)
	if err != nil {
		return err
	}
	return s.acknowledge(ctx, update.CallbackID, text)
}

func parseCallback(data string) (string, string, bool) {
	if len(data) > maxCallbackBytes {
		return "", "", false
	}
	action, jobID, found := strings.Cut(data, ":")
	if !found || jobID == "" || strings.Contains(jobID, ":") {
		return "", "", false
	}
	return action, jobID, true
}

func (s *Step) acknowledge(ctx context.Context, callbackID, text string) error {
	if callbackID == "" {
		return nil
	}
	if err := s.deps.Messenger.Acknowledge(ctx, callbackID, text); err != nil {
		return fmt.Errorf("acknowledge callback %s: %w", callbackID, err)
	}
	return nil
}

func (s *Step) transition(ctx context.Context, userID, jobID, action string, update app.Update) (string, error) {
	to := targetState(action)
	now, actor := s.deps.Clock.Now(), actorOf(update)
	current, existed, err := s.ensureApplication(ctx, userID, jobID, now, actor, update)
	if err != nil {
		return "", err
	}
	if current.JobID == "" {
		return alreadyRecorded, nil
	}
	updated, err := applications.TransitionBy(current, to, now, actor, actionID(update, action))
	if err != nil {
		return "Cannot mark this job " + string(to) + ": " + escape(clip(err.Error(), 160)), nil
	}
	if err := s.deps.Applications.PutApplication(ctx, updated, current.Version); err != nil {
		if errors.Is(err, app.ErrConflict) {
			return alreadyRecorded, nil
		}
		return "", fmt.Errorf("store application %s: %w", jobID, err)
	}
	if existed && updated.State == current.State {
		return "Already " + string(to) + ".", nil
	}
	return "Marked " + string(to) + ".", nil
}

func targetState(action string) applications.State {
	switch action {
	case "ignore":
		return applications.Ignored
	case "applied":
		return applications.Applied
	default:
		return applications.Saved
	}
}

func (s *Step) ensureApplication(ctx context.Context, userID, jobID string, now time.Time, actor string, update app.Update) (applications.Application, bool, error) {
	current, err := s.deps.Applications.GetApplication(ctx, userID, jobID)
	if err == nil {
		return current, true, nil
	}
	if !errors.Is(err, app.ErrNotFound) {
		return applications.Application{}, false, fmt.Errorf("load application %s: %w", jobID, err)
	}
	initial, err := applications.NewApplication(userID, jobID, now, actor, actionID(update, "discovered"))
	if err != nil {
		return applications.Application{}, false, fmt.Errorf("new application %s: %w", jobID, err)
	}
	if err := s.deps.Applications.PutApplication(ctx, initial, 0); err != nil {
		if errors.Is(err, app.ErrConflict) {
			return applications.Application{}, false, nil
		}
		return applications.Application{}, false, fmt.Errorf("create application %s: %w", jobID, err)
	}
	current, err = s.deps.Applications.GetApplication(ctx, userID, jobID)
	if err != nil {
		return applications.Application{}, false, fmt.Errorf("reload application %s: %w", jobID, err)
	}
	return current, false, nil
}

func (s *Step) feedback(ctx context.Context, userID, jobID, action string, update app.Update) (string, error) {
	preference := candidates.More
	if action == "less" {
		preference = candidates.Less
	}
	entry := candidates.UserFeedback{
		UserID: userID, JobID: jobID, Preference: preference,
		ChangedAt: s.deps.Clock.Now(), ActionID: actionID(update, action),
	}
	current, err := s.deps.Applications.GetFeedback(ctx, userID, jobID)
	if err != nil && !errors.Is(err, app.ErrNotFound) {
		return "", fmt.Errorf("load feedback %s: %w", jobID, err)
	}
	if err := s.deps.Applications.PutFeedback(ctx, entry, current.Version); err != nil {
		if errors.Is(err, app.ErrConflict) {
			return alreadyRecorded, nil
		}
		return "", fmt.Errorf("store feedback %s: %w", jobID, err)
	}
	return "Recorded " + string(preference) + " like this.", nil
}
