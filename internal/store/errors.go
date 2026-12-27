package store

import "errors"

var (
	ErrNotFound      = errors.New("not found")
	ErrConflict      = errors.New("conflict")
	ErrExpired       = errors.New("expired")
	ErrUsed          = errors.New("used")
	ErrEmailMismatch = errors.New("email mismatch")
	ErrInvalid       = errors.New("invalid")
	ErrLastOwner     = errors.New("last owner")
	ErrOpenBills     = errors.New("open bills")
	ErrHasPayments   = errors.New("has payments")
	ErrCancelled     = errors.New("cancelled")
	ErrRevoked       = errors.New("revoked")
)
