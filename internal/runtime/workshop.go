package runtime

import (
	"context"
	"log/slog"

	"github.com/LESdylan/automate/internal/application/workshop"
	"github.com/LESdylan/automate/internal/config"
	"github.com/LESdylan/automate/internal/infrastructure/aitool"
)

func NewWorkshop(ctx context.Context, c config.Config, logger *slog.Logger, tools ...workshop.Tool) (*workshop.Runner, func() error, error) {
	s, err := openStorage(ctx, c)
	if err != nil {
		return nil, nil, err
	}
	if len(tools) == 0 {
		tools = aitool.DefaultTools()
	}
	runner := workshop.NewRunner(workshop.Config{
		PrimaryUser: primaryUser(c),
	}, workshop.Deps{
		State:   s.state,
		Tasks:   s.tasks,
		Jobs:    s.jobs,
		Matches: s.matches,
		Tools:   tools,
		Clock:   clock{},
		Log:     logger,
	})
	closer := s.close
	if closer == nil {
		closer = func() error { return nil }
	}
	return runner, closer, nil
}
