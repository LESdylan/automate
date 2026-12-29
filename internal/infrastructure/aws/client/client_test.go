package client

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	sdk "github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
)

func TestEmulationRequiresAnEndpoint(t *testing.T) {
	for _, tc := range []struct {
		name string
		o    Options
		ok   bool
	}{
		{"emulation without endpoint", Options{Region: "us-east-1", Emulation: true}, false},
		{"emulation with blank endpoint", Options{Region: "us-east-1", Emulation: true, Endpoint: " "}, false},
		{"emulation with endpoint", Options{Region: "us-east-1", Emulation: true, Endpoint: "http://127.0.0.1:8000"}, true},
		{"no region", Options{Emulation: true, Endpoint: "http://127.0.0.1:8000"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Load(t.Context(), tc.o)
			if (err == nil) != tc.ok {
				t.Fatal(tc.o, err)
			}
		})
	}
}

func TestBoundedRetryer(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/x-amz-json-1.0")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"__type":"InternalServerError","message":"try again"}`))
	}))
	defer srv.Close()
	client, err := DynamoDB(t.Context(), Options{Region: "us-east-1", Emulation: true, Endpoint: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.GetItem(t.Context(), &sdk.GetItemInput{
		TableName: aws.String("jobradar"),
		Key:       map[string]types.AttributeValue{"PK": &types.AttributeValueMemberS{Value: "SYS"}},
	})
	if err == nil {
		t.Fatal("expected the server error to surface")
	}
	if got := calls.Load(); got != 3 {
		t.Fatalf("attempts = %d, want at most 3", got)
	}
}

func TestEmulationUsesStaticCredentials(t *testing.T) {
	cfg, err := Load(t.Context(), Options{Region: "us-east-1", Emulation: true, Endpoint: "http://127.0.0.1:8000"})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Region != "us-east-1" {
		t.Fatal(cfg.Region)
	}
	creds, err := cfg.Credentials.Retrieve(context.Background())
	if err != nil || creds.AccessKeyID != "emulation" {
		t.Fatal(creds, err)
	}
	if cfg.RetryMaxAttempts != 3 {
		t.Fatalf("retry attempts = %d", cfg.RetryMaxAttempts)
	}
}

func TestServiceClientsNeedAnEndpointForEmulation(t *testing.T) {
	o := Options{Region: "us-east-1", Emulation: true}
	if _, err := SSM(t.Context(), o); err == nil {
		t.Fatal("ssm accepted emulation without an endpoint")
	}
	if _, err := FreeTier(t.Context(), o); err == nil {
		t.Fatal("freetier accepted emulation without an endpoint")
	}
	if _, err := Scheduler(t.Context(), o); err == nil {
		t.Fatal("scheduler accepted emulation without an endpoint")
	}
	if _, err := DynamoDB(t.Context(), o); err == nil {
		t.Fatal("dynamodb accepted emulation without an endpoint")
	}
}
