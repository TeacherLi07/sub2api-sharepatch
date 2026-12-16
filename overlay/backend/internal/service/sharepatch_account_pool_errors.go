package service

import (
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/sharepatch"
)

// sharepatchAccountPoolCreateError turns a missing-pool foreign-key failure into
// a client error while leaving all other persistence failures unchanged.
func sharepatchAccountPoolCreateError(err error) error {
	if sharepatch.IsInvalidAccountPoolAssignmentError(err) {
		return infraerrors.BadRequest("INVALID_BILLING_POOL", "billing pool does not exist")
	}
	return err
}
