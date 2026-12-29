package schedule

import (
	"context"
	"errors"
	"fmt"
	"strings"

	sdk "github.com/aws/aws-sdk-go-v2/service/scheduler"
	"github.com/aws/aws-sdk-go-v2/service/scheduler/types"
)

type API interface {
	GetSchedule(context.Context, *sdk.GetScheduleInput, ...func(*sdk.Options)) (*sdk.GetScheduleOutput, error)
	UpdateSchedule(context.Context, *sdk.UpdateScheduleInput, ...func(*sdk.Options)) (*sdk.UpdateScheduleOutput, error)
}

type Switch struct {
	api  API
	name string
}

func New(api API, name string) *Switch { return &Switch{api: api, name: name} }

func (s *Switch) Disable(ctx context.Context) error {
	if strings.TrimSpace(s.name) == "" {
		return errors.New("schedule name required")
	}
	out, err := s.api.GetSchedule(ctx, &sdk.GetScheduleInput{Name: &s.name})
	if err != nil {
		return fmt.Errorf("read schedule: %w", err)
	}
	if out.State == types.ScheduleStateDisabled {
		return nil
	}
	_, err = s.api.UpdateSchedule(ctx, &sdk.UpdateScheduleInput{
		Name:                       out.Name,
		GroupName:                  out.GroupName,
		Description:                out.Description,
		ScheduleExpression:         out.ScheduleExpression,
		ScheduleExpressionTimezone: out.ScheduleExpressionTimezone,
		StartDate:                  out.StartDate,
		EndDate:                    out.EndDate,
		KmsKeyArn:                  out.KmsKeyArn,
		ActionAfterCompletion:      out.ActionAfterCompletion,
		FlexibleTimeWindow:         out.FlexibleTimeWindow,
		Target:                     out.Target,
		State:                      types.ScheduleStateDisabled,
	})
	if err != nil {
		return fmt.Errorf("disable schedule: %w", err)
	}
	return nil
}
