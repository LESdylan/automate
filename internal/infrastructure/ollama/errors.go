package ollama

import "fmt"

type Kind string

const (
	Unavailable   Kind = "unavailable"
	InvalidAnswer Kind = "invalid_answer"
	TooLarge      Kind = "too_large"
)

type Error struct {
	Kind   Kind
	Status int
	Err    error
}

func (e Error) Error() string {
	switch {
	case e.Err != nil && e.Status != 0:
		return fmt.Sprintf("ollama %s (status %d): %s", e.Kind, e.Status, e.Err)
	case e.Err != nil:
		return fmt.Sprintf("ollama %s: %s", e.Kind, e.Err)
	case e.Status != 0:
		return fmt.Sprintf("ollama %s (status %d)", e.Kind, e.Status)
	default:
		return "ollama " + string(e.Kind)
	}
}

func (e Error) Unwrap() error { return e.Err }
