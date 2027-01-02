package tasks

import (
	"errors"
	"fmt"
	"time"
	"unicode/utf8"
)

type State string

const (
	Open State = "open"
	Done State = "done"
)

const (
	MaxResultBytes = 6000
	MaxOpen        = 20
	Lifetime       = 30 * 24 * time.Hour
)

type Task struct {
	TaskID, Recipe, UserID, JobID string
	State                         State
	Attempts, PartsSent           int64
	Failed                        bool
	Result, Tool                  string
	CreatedAt, UpdatedAt          time.Time
	ExpiresAt                     time.Time
	Version                       int64
}

func validPart(name, s string) error {
	if len(s) == 0 || len(s) > 64 {
		return fmt.Errorf("%s length %d out of range [1, 64]", name, len(s))
	}
	for i := range len(s) {
		b := s[i]
		ok := (b >= 'A' && b <= 'Z') ||
			(b >= 'a' && b <= 'z') ||
			(b >= '0' && b <= '9') ||
			b == '_' || b == '-' || b == '.' || b == ':'
		if !ok {
			return fmt.Errorf("%s contains invalid byte %q", name, b)
		}
	}
	return nil
}

func NewID(recipe, userID, jobID string) (string, error) {
	if err := validPart("recipe", recipe); err != nil {
		return "", err
	}
	if err := validPart("user_id", userID); err != nil {
		return "", err
	}
	if err := validPart("job_id", jobID); err != nil {
		return "", err
	}
	return recipe + "#" + userID + "#" + jobID, nil
}

func (t Task) Validate() error {
	wantID, err := NewID(t.Recipe, t.UserID, t.JobID)
	if err != nil {
		return err
	}
	if t.TaskID != wantID {
		return fmt.Errorf("task_id %q does not match %q", t.TaskID, wantID)
	}
	switch t.State {
	case Open, Done:
	default:
		return fmt.Errorf("invalid state %q", t.State)
	}
	if t.Attempts < 0 {
		return errors.New("negative attempts")
	}
	if t.PartsSent < 0 {
		return errors.New("negative parts_sent")
	}
	if len(t.Result) > MaxResultBytes {
		return fmt.Errorf("result exceeds %d bytes", MaxResultBytes)
	}
	if !utf8.ValidString(t.Result) {
		return errors.New("result is not valid utf-8")
	}
	if len(t.Tool) > 32 {
		return errors.New("tool exceeds 32 bytes")
	}
	if t.CreatedAt.IsZero() {
		return errors.New("created_at is required")
	}
	if t.ExpiresAt.IsZero() {
		return errors.New("expires_at is required")
	}
	if t.State == Open && (t.Result != "" || t.Failed) {
		return errors.New("open task cannot have result or failed")
	}
	return nil
}
