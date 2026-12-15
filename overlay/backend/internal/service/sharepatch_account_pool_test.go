package service

import (
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/sharepatch"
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
