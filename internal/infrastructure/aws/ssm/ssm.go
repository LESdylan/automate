package ssm

import (
	"context"
	"errors"
	"fmt"
	"strings"

	sdk "github.com/aws/aws-sdk-go-v2/service/ssm"
)

type API interface {
	GetParameter(context.Context, *sdk.GetParameterInput, ...func(*sdk.Options)) (*sdk.GetParameterOutput, error)
}

func Token(ctx context.Context, api API, name string) (string, error) {
	if strings.TrimSpace(name) == "" {
		return "", errors.New("ssm parameter name required")
	}
	out, err := api.GetParameter(ctx, &sdk.GetParameterInput{Name: &name, WithDecryption: new(true)})
	if err != nil {
		return "", fmt.Errorf("read token parameter: %w", err)
	}
	if out.Parameter == nil || out.Parameter.Value == nil {
		return "", errors.New("token parameter has no value")
	}
	value := strings.TrimSpace(*out.Parameter.Value)
	if value == "" {
		return "", errors.New("token parameter is empty")
	}
	return value, nil
}
