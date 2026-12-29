package schedule

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	sdk "github.com/aws/aws-sdk-go-v2/service/scheduler"
	"github.com/aws/aws-sdk-go-v2/service/scheduler/types"
)

type fakeAPI struct {
	getCalls    int
	updateCalls int
	out         *sdk.GetScheduleOutput
	getErr      error
	updateErr   error
	updated     *sdk.UpdateScheduleInput
}

func (f *fakeAPI) GetSchedule(_ context.Context, _ *sdk.GetScheduleInput, _ ...func(*sdk.Options)) (*sdk.GetScheduleOutput, error) {
	f.getCalls++
	return f.out, f.getErr
}

func (f *fakeAPI) UpdateSchedule(_ context.Context, in *sdk.UpdateScheduleInput, _ ...func(*sdk.Options)) (*sdk.UpdateScheduleOutput, error) {
	f.updateCalls++
	f.updated = in
	return &sdk.UpdateScheduleOutput{}, f.updateErr
}

func fullSchedule(state types.ScheduleState) *sdk.GetScheduleOutput {
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	end := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	return &sdk.GetScheduleOutput{
		Name:                       aws.String("jobradar-tick"),
		GroupName:                  aws.String("default"),
		Arn:                        aws.String("arn:aws:scheduler:us-east-1:000000000000:schedule/default/jobradar-tick"),
		State:                      state,
		Description:                aws.String("one tick per minute"),
		ScheduleExpression:         aws.String("rate(1 minute)"),
		ScheduleExpressionTimezone: aws.String("UTC"),
		StartDate:                  &start,
		EndDate:                    &end,
		KmsKeyArn:                  aws.String("arn:aws:kms:us-east-1:000000000000:key/1"),
		ActionAfterCompletion:      types.ActionAfterCompletionDelete,
		FlexibleTimeWindow:         &types.FlexibleTimeWindow{Mode: types.FlexibleTimeWindowModeOff, MaximumWindowInMinutes: aws.Int32(0)},
		Target: &types.Target{
			Arn:     aws.String("arn:aws:lambda:us-east-1:000000000000:function:jobradar-discovery"),
			RoleArn: aws.String("arn:aws:iam::000000000000:role/jobradar-scheduler"),
			Input:   aws.String(`{"source":"scheduler"}`),
			RetryPolicy: &types.RetryPolicy{
				MaximumEventAgeInSeconds: aws.Int32(60),
				MaximumRetryAttempts:     aws.Int32(0),
			},
		},
	}
}

func TestDisablePreservesEveryField(t *testing.T) {
	out := fullSchedule(types.ScheduleStateEnabled)
	api := &fakeAPI{out: out}
	if err := New(api, "jobradar-tick").Disable(t.Context()); err != nil {
		t.Fatal(err)
	}
	if api.getCalls != 1 || api.updateCalls != 1 {
		t.Fatalf("calls = %d get, %d update", api.getCalls, api.updateCalls)
	}
	want := &sdk.UpdateScheduleInput{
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
	}
	if !reflect.DeepEqual(api.updated, want) {
		t.Fatalf("update = %+v, want %+v", api.updated, want)
	}
}

func TestDisableErrors(t *testing.T) {
	failure := errors.New("schedule failure")
	for _, tc := range []struct {
		name        string
		schedule    string
		out         *sdk.GetScheduleOutput
		getErr      error
		updateErr   error
		wantErr     bool
		wantUpdates int
	}{
		{"already disabled", "jobradar-tick", fullSchedule(types.ScheduleStateDisabled), nil, nil, false, 0},
		{"read failure", "jobradar-tick", nil, failure, nil, true, 0},
		{"update failure", "jobradar-tick", fullSchedule(types.ScheduleStateEnabled), nil, failure, true, 1},
		{"no name", " ", nil, nil, nil, true, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api := &fakeAPI{out: tc.out, getErr: tc.getErr, updateErr: tc.updateErr}
			err := New(api, tc.schedule).Disable(t.Context())
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v, want error %v", err, tc.wantErr)
			}
			if tc.getErr != nil && !errors.Is(err, tc.getErr) || tc.updateErr != nil && !errors.Is(err, tc.updateErr) {
				t.Fatalf("error not wrapped: %v", err)
			}
			if api.updateCalls != tc.wantUpdates {
				t.Fatalf("updates = %d, want %d", api.updateCalls, tc.wantUpdates)
			}
		})
	}
}

func TestDisableIsIdempotent(t *testing.T) {
	api := &fakeAPI{out: fullSchedule(types.ScheduleStateEnabled)}
	s := New(api, "jobradar-tick")
	if err := s.Disable(t.Context()); err != nil {
		t.Fatal(err)
	}
	api.out.State = types.ScheduleStateDisabled
	if err := s.Disable(t.Context()); err != nil {
		t.Fatal(err)
	}
	if api.updateCalls != 1 {
		t.Fatalf("updates = %d, want one per state change", api.updateCalls)
	}
}
