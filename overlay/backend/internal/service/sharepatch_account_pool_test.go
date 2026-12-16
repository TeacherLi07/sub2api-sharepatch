package service

import (
	"testing"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/sharepatch"
	"github.com/lib/pq"
)

func TestBuildAccountForCreateCarriesChosenBillingPoolOnlyOnInsert(t *testing.T) {
	poolID := int64(42)
	account, err := buildAccountForCreate(&CreateAccountInput{
		Name:          "pooled-account",
		Platform:      "openai",
		Type:          "apikey",
		Credentials:   map[string]any{"api_key": "test"},
		BillingPoolID: &poolID,
	}, map[string]any{sharepatch.AccountPoolExtraKey: int64(7)})
	if err != nil {
		t.Fatal(err)
	}
	if got := account.Extra[sharepatch.AccountPoolExtraKey]; got != poolID {
		t.Fatalf("internal pool bridge = %#v, want %d", got, poolID)
	}

	unassigned, err := buildAccountForCreate(&CreateAccountInput{
		Name:        "unassigned-account",
		Platform:    "openai",
		Type:        "apikey",
		Credentials: map[string]any{"api_key": "test"},
	}, map[string]any{sharepatch.AccountPoolExtraKey: int64(7)})
	if err != nil {
		t.Fatal(err)
	}
	if _, exists := unassigned.Extra[sharepatch.AccountPoolExtraKey]; exists {
		t.Fatal("a caller-supplied internal pool key survived account normalization")
	}
}

func TestInvalidBillingPoolErrorsAreClientErrors(t *testing.T) {
	poolID := int64(-1)
	_, err := buildAccountForCreate(&CreateAccountInput{
		Name:          "negative-pool",
		Platform:      "openai",
		Type:          "apikey",
		Credentials:   map[string]any{"api_key": "test"},
		BillingPoolID: &poolID,
	}, nil)
	if infraerrors.Code(err) != 400 || infraerrors.Reason(err) != "INVALID_BILLING_POOL" {
		t.Fatalf("negative pool error = code %d reason %q (%v)", infraerrors.Code(err), infraerrors.Reason(err), err)
	}

	createErr := sharepatchAccountPoolCreateError(&pq.Error{
		Code: "23503", Constraint: "sharepatch_account_pools_pool_id_fkey",
	})
	if infraerrors.Code(createErr) != 400 || infraerrors.Message(createErr) != "billing pool does not exist" {
		t.Fatalf("missing pool error = code %d message %q", infraerrors.Code(createErr), infraerrors.Message(createErr))
	}
}
