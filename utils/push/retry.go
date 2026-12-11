package push

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"
)

// RetryError is a push that failed and can pass if it is sent again: the push service did not answer, is busy (429) or
// failed (5xx), or refused the credential's token as too old. Any other failure is sent again to fail again.
type RetryError struct {
	Err error
	// After is how long the push service said to wait (its Retry-After, in seconds), if it said
	After time.Duration
	// NewToken is a refused token of the credential, which the next send makes again: it is worth one more send only
	NewToken bool
}

func (e *RetryError) Error() string { return e.Err.Error() }
func (e *RetryError) Unwrap() error { return e.Err }

// CredentialError is a push that the push service refused the credential of (401 or 403), not the device
type CredentialError struct{ error }

func (e *CredentialError) Unwrap() error { return e.error }

// refusal is err, the push service's refusal of a push: a RetryError if the service is busy (429) or failed (5xx),
// and a CredentialError if it refused the credential
func refusal(resp *http.Response, err error) error {
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return &CredentialError{err}
	}
	if resp.StatusCode != http.StatusTooManyRequests && resp.StatusCode < http.StatusInternalServerError {
		return err
	}
	seconds, _ := strconv.Atoi(resp.Header.Get("Retry-After"))
	return &RetryError{Err: err, After: time.Duration(seconds) * time.Second}
}

// Retry sends, and sends again each RetryError after the next of waits, or what the push service said if that is
// longer, so it sends at most once more than there are waits. A send with a new token is sent at once, and once. It
// stops when stop closes, when ctx is done, and when the next wait ends after ctx's deadline. It is how many times it
// sent, and the last send's error.
func Retry(ctx context.Context, stop <-chan struct{}, waits []time.Duration, send func() error) (attempts int, err error) {
	newToken := false
	for {
		err = send()
		attempts++
		retry, ok := errors.AsType[*RetryError](err)
		if !ok || attempts > len(waits) || (retry.NewToken && newToken) || ctx.Err() != nil {
			return attempts, err
		}
		wait := max(waits[attempts-1], retry.After)
		if retry.NewToken {
			newToken, wait = true, 0
		}
		if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) < wait {
			return attempts, err
		}
		timer := time.NewTimer(wait)
		select {
		case <-timer.C:
		case <-stop:
			timer.Stop()
			return attempts, err
		case <-ctx.Done():
			timer.Stop()
			return attempts, err
		}
	}
}
