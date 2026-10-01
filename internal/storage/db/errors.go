package db

import "errors"

var ErrNotFound = errors.New("not found")

// ErrRegistrationClosed is returned by RegisterUser when the instance already
// has users and registration of additional users is not allowed.
var ErrRegistrationClosed = errors.New("registration closed")
