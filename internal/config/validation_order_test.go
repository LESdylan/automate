package config

import (
	"strings"
	"testing"
)

func TestValidationReportsTheTelegramAPIAddressBeforeDiscovery(t *testing.T) {
	for _, input := range []string{
		`{"telegram":{"api_base_url":"bad"},"discovery":{"max_sources":-1}}`,
		`{"telegram":{"api_base_url":"bad"},"source_discovery":{"max_per_day":0}}`,
	} {
		_, err := Parse(t.Context(), []byte(input))
		if err == nil || !strings.Contains(err.Error(), "invalid API base URL") {
			t.Errorf("%s: %v", input, err)
		}
	}
}

func TestTickDecodeErrorNamesNoInternalType(t *testing.T) {
	_, err := Parse(t.Context(), []byte(`{"tick":"x"}`))
	if err == nil || strings.Contains(err.Error(), "rawTickStrings") {
		t.Error(err)
	}
}
