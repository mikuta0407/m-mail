package db

import "errors"

var ErrNotFound = errors.New("not found")

// ErrRegistrationClosed is returned by RegisterUser when the instance already
// has users and registration of additional users is not allowed.
var ErrRegistrationClosed = errors.New("registration closed")

// ErrAccountLimitReached is returned by CreateAccountLimited when the user
// already has the maximum number of mail accounts.
var ErrAccountLimitReached = errors.New("account limit reached")

// ErrFilterOrderMismatch is returned by ReorderFilters when the IDs given
// are not exactly the user's filters (e.g. one was added or deleted
// meanwhile).
var ErrFilterOrderMismatch = errors.New("filter order does not match the filters")
