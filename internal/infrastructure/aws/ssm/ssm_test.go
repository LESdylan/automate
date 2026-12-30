package ssm

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	sdk "github.com/aws/aws-sdk-go-v2/service/ssm"
	"github.com/aws/aws-sdk-go-v2/service/ssm/types"
)

type fakeAPI struct {
	calls int
	in    *sdk.GetParameterInput
	out   *sdk.GetParameterOutput
	err   error
}

func (f *fakeAPI) GetParameter(_ context.Context, in *sdk.GetParameterInput, _ ...func(*sdk.Options)) (*sdk.GetParameterOutput, error) {
	f.calls++
	f.in = in
	return f.out, f.err
}

type tokenTestCase struct {
	name    string
	param   string
	out     *sdk.GetParameterOutput
	err     error
	want    string
	wantErr bool
}

func TestToken(t *testing.T) {
	failure := errors.New("access denied")
	for _, tc := range []tokenTestCase{
		{
			name:  "decrypted value",
			param: "jobradar/telegram-token",
			out:   &sdk.GetParameterOutput{Parameter: &types.Parameter{Value: aws.String(" 123456:token ")}},
			want:  "123456:token",
		},
		{
			name:    "api error",
			param:   "jobradar/telegram-token",
			err:     failure,
			wantErr: true,
		},
		{
			name:    "no parameter",
			param:   "jobradar/telegram-token",
			out:     &sdk.GetParameterOutput{},
			wantErr: true,
		},
		{
			name:    "no value",
			param:   "jobradar/telegram-token",
			out:     &sdk.GetParameterOutput{Parameter: &types.Parameter{}},
			wantErr: true,
		},
		{
			name:    "empty value",
			param:   "jobradar/telegram-token",
			out:     &sdk.GetParameterOutput{Parameter: &types.Parameter{Value: aws.String("   ")}},
			wantErr: true,
		},
		{
			name:    "no name",
			param:   " ",
			wantErr: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runTokenCase(t, tc)
		})
	}
}

func runTokenCase(t *testing.T, tc tokenTestCase) {
	t.Helper()
	api := &fakeAPI{out: tc.out, err: tc.err}
	got, err := Token(t.Context(), api, tc.param)
	if (err != nil) != tc.wantErr || got != tc.want {
		t.Fatalf("token = %q, err = %v", got, err)
	}
	if tc.wantErr && strings.Contains(err.Error(), "123456:token") {
		t.Fatalf("error carries the secret: %v", err)
	}
	if tc.err != nil && !errors.Is(err, tc.err) {
		t.Fatalf("error not wrapped: %v", err)
	}
	if strings.TrimSpace(tc.param) == "" {
		if api.calls != 0 {
			t.Fatal("called the API without a name")
		}
		return
	}
	if api.calls != 1 || api.in.Name == nil || *api.in.Name != tc.param || api.in.WithDecryption == nil || !*api.in.WithDecryption {
		t.Fatalf("input = %+v", api.in)
	}
}
