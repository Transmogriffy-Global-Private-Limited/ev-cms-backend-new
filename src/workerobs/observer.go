// Package workerobs defines the small operational-observation socket used by
// long-running domain loops. It deliberately contains no platform policy.
package workerobs

import (
	"context"
	"errors"
)

type Observer interface {
	Heartbeat(context.Context, string, string) error
	JobCompleted(context.Context, string, string) error
	MarkUnhealthy(context.Context, string, string) error
	// ItemsFailing records how many single records the last pass could not
	// process (0 clears it). It never changes the worker's health.
	ItemsFailing(context.Context, string, string, int) error
}

// itemError is the failure of one record (a bill, an invoice, a command). The
// loop that met it is fine and went on with the other records.
type itemError struct{ err error }

func (failure *itemError) Error() string { return failure.err.Error() }
func (failure *itemError) Unwrap() error { return failure.err }

// Item marks err as the failure of one record. Nil stays nil.
func Item(err error) error {
	if err == nil {
		return nil
	}
	return &itemError{err: err}
}

// Split separates the outcome of a pass: fault is everything that is not a
// single record's failure (nil when there is none) and makes the worker
// unhealthy; items counts the records that failed and only raises an alert.
func Split(err error) (fault error, items int) {
	if err == nil {
		return nil, 0
	}
	if _, single := err.(*itemError); single {
		return nil, 1
	}
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		var faults []error
		for _, part := range joined.Unwrap() {
			partFault, partItems := Split(part)
			faults, items = append(faults, partFault), items+partItems
		}
		return errors.Join(faults...), items
	}
	if inner := errors.Unwrap(err); inner != nil {
		if innerFault, innerItems := Split(inner); innerItems > 0 {
			return innerFault, innerItems
		}
	}
	return err, 0
}
