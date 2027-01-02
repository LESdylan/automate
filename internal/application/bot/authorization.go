package bot

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"

	app "github.com/LESdylan/automate/internal/application"
	"github.com/LESdylan/automate/internal/domain/applications"
	"github.com/LESdylan/automate/internal/domain/candidates"
)

const (
	adminOnly       = "Only admins can use this command."
	accountDisabled = "This account is disabled."
)

type role int

const (
	member role = iota + 1
	admin
)

func (r role) String() string {
	switch r {
	case member:
		return "member"
	case admin:
		return "admin"
	default:
		return "unlisted"
	}
}

type request struct {
	update   app.Update
	user     string
	args     []string
	keyboard *[][]app.Button
}

type commandSpec struct {
	role      role
	profile   bool
	discovery bool
	tasks     bool
	run       func(*Step, context.Context, request) (string, error)
}

type callbackSpec struct {
	role role
	run  func(s *Step, ctx context.Context, userID, jobID, action string, update app.Update) (string, error)
}

func commandTable() map[string]commandSpec {
	return map[string]commandSpec{
		"start": {role: member, run: (*Step).help},
		"help":  {role: member, run: (*Step).help},
		"latest": {role: member, profile: true, run: func(s *Step, ctx context.Context, r request) (string, error) {
			return s.matchList(ctx, r, "Latest matches", false)
		}},
		"top": {role: member, profile: true, run: func(s *Step, ctx context.Context, r request) (string, error) {
			return s.matchList(ctx, r, "Top matches", true)
		}},
		"saved": {role: member, profile: true, run: func(s *Step, ctx context.Context, r request) (string, error) {
			return s.applicationList(ctx, r.user, "Saved jobs", applications.Saved)
		}},
		"applied": {role: member, profile: true, run: func(s *Step, ctx context.Context, r request) (string, error) {
			return s.applicationList(ctx, r.user, "Applied jobs", applications.Applied)
		}},
		"preferences":   {role: member, profile: true, run: (*Step).preferences},
		"keys":          {role: member, profile: true, run: (*Step).keys},
		"prep":          {role: admin, profile: true, tasks: true, run: (*Step).prep},
		"stats":         {role: member, profile: true, run: (*Step).stats},
		"companies":     {role: member, run: (*Step).companies},
		"sources":       {role: member, run: (*Step).sourceList},
		"suggest":       {role: member, discovery: true, run: (*Step).suggest},
		"approve":       {role: admin, discovery: true, run: (*Step).approve},
		"reject":        {role: admin, discovery: true, run: (*Step).rejectCandidate},
		"addcompany":    {role: admin, run: (*Step).addCompany},
		"removecompany": {role: admin, run: (*Step).removeCompany},
		"health":        {role: admin, run: (*Step).health},
		"budget":        {role: admin, run: (*Step).budget},
		"pause":         {role: admin, run: (*Step).pause},
		"resume":        {role: admin, run: (*Step).resume},
	}
}

func callbackTable() map[string]callbackSpec {
	return map[string]callbackSpec{
		"save":    {role: member, run: (*Step).transition},
		"ignore":  {role: member, run: (*Step).transition},
		"applied": {role: member, run: (*Step).transition},
		"more":    {role: member, run: (*Step).feedback},
		"less":    {role: member, run: (*Step).feedback},
		"prep":    {role: admin, run: (*Step).prepButton},
	}
}

func (s *Step) isAdmin(update app.Update) bool {
	return slices.Contains(s.cfg.AdminUserIDs, update.UserID)
}

func (s *Step) permits(required role, update app.Update) bool {
	return required == member || required == admin && s.isAdmin(update)
}

func (s *Step) directory(ctx context.Context) ([]candidates.User, error) {
	out := make([]candidates.User, 0, len(s.cfg.UserIDs))
	for _, id := range s.cfg.UserIDs {
		user, err := s.deps.Matches.GetUser(ctx, id)
		if errors.Is(err, app.ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("load user %s: %w", id, err)
		}
		out = append(out, user)
	}
	return out, nil
}

func sender(users []candidates.User, update app.Update) (string, bool) {
	identity := strconv.FormatInt(update.UserID, 10)
	var byChat []candidates.User
	for _, user := range users {
		if user.TelegramUserID == identity {
			return user.UserID, !user.Enabled
		}
		if user.ChatID != nil && *user.ChatID == identity {
			byChat = append(byChat, user)
		}
	}
	if len(byChat) == 1 {
		return byChat[0].UserID, !byChat[0].Enabled
	}
	return "", false
}
