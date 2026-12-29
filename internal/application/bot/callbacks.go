package bot

import (
	"context"
	"errors"
	"fmt"
	"strings"

	app "github.com/univers42/jobRadar42/internal/application"
	"github.com/univers42/jobRadar42/internal/domain/applications"
	"github.com/univers42/jobRadar42/internal/domain/candidates"
)

const maxCallbackBytes = 64

func (s *Step) callback(ctx context.Context, update app.Update) error {
	action, jobID, ok := parseCallback(update.Callback)
	if !ok {
		return s.acknowledge(ctx, update.CallbackID, "")
	}
	user, err := s.user(ctx, update)
	if err != nil {
		return err
	}
	if user == "" {
		return s.acknowledge(ctx, update.CallbackID, noProfile)
	}
	var text string
	switch action {
	case "more", "less":
		text, err = s.feedback(ctx, user, jobID, action, update)
	default:
		text, err = s.transition(ctx, user, jobID, action, update)
	}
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
	switch action {
	case "save", "ignore", "applied", "more", "less":
		return action, jobID, true
	default:
		return "", "", false
	}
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
	to := applications.Saved
	switch action {
	case "ignore":
		to = applications.Ignored
	case "applied":
		to = applications.Applied
	}
	now, actor := s.deps.Clock.Now(), actorOf(update)
	current, err := s.deps.Applications.GetApplication(ctx, userID, jobID)
	existed := err == nil
	if err != nil && !errors.Is(err, app.ErrNotFound) {
		return "", fmt.Errorf("load application %s: %w", jobID, err)
	}
	if !existed {
		var initial applications.Application
		initial, err = applications.NewApplication(userID, jobID, now, actor, actionID(update, "discovered"))
		if err != nil {
			return "", fmt.Errorf("new application %s: %w", jobID, err)
		}
		if err := s.deps.Applications.PutApplication(ctx, initial, 0); err != nil {
			if errors.Is(err, app.ErrConflict) {
				return "Already recorded.", nil
			}
			return "", fmt.Errorf("create application %s: %w", jobID, err)
		}
		current, err = s.deps.Applications.GetApplication(ctx, userID, jobID)
		if err != nil {
			return "", fmt.Errorf("reload application %s: %w", jobID, err)
		}
	}
	updated, err := applications.TransitionBy(current, to, now, actor, actionID(update, action))
	if err != nil {
		return "Cannot mark this job " + string(to) + ": " + escape(clip(err.Error(), 160)), nil
	}
	if err := s.deps.Applications.PutApplication(ctx, updated, current.Version); err != nil {
		if errors.Is(err, app.ErrConflict) {
			return "Already recorded.", nil
		}
		return "", fmt.Errorf("store application %s: %w", jobID, err)
	}
	if existed && updated.State == current.State {
		return "Already " + string(to) + ".", nil
	}
	return "Marked " + string(to) + ".", nil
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
			return "Already recorded.", nil
		}
		return "", fmt.Errorf("store feedback %s: %w", jobID, err)
	}
	return "Recorded " + string(preference) + " like this.", nil
}
