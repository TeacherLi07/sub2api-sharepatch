package sharepatch

import (
	"errors"
	"fmt"
	"testing"

	"github.com/lib/pq"
)

func TestIsInvalidAccountPoolAssignmentError(t *testing.T) {
	fkErr := &pq.Error{Code: "23503", Constraint: "sharepatch_account_pools_pool_id_fkey"}
	if !IsInvalidAccountPoolAssignmentError(fmt.Errorf("create account: %w", fkErr)) {
		t.Fatal("wrapped missing-pool foreign-key error was not recognized")
	}
	for _, err := range []error{
		errors.New("offline"),
		&pq.Error{Code: "23505", Constraint: "accounts_name_key"},
		&pq.Error{Code: "23503", Constraint: "some_other_foreign_key"},
	} {
		if IsInvalidAccountPoolAssignmentError(err) {
			t.Fatalf("unrelated error was recognized: %v", err)
		}
	}
}
