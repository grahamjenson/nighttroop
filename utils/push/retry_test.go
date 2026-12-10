package push

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// A send is sent again only for a RetryError, at most once for each wait, and once only for a new token
func TestRetry(t *testing.T) {
	retry, newToken, refused := &RetryError{Err: errors.New("busy")}, &RetryError{Err: errors.New("old token"), NewToken: true}, errors.New("refused")
	waits := []time.Duration{time.Millisecond, 2 * time.Millisecond}
	tests := []struct {
		name     string
		answers  []error
		attempts int
		err      error
	}{
		{"a push that is sent", []error{nil}, 1, nil},
		{"a push that cannot pass is not sent again", []error{refused, nil}, 1, refused},
		{"a push that can pass is sent again", []error{retry, nil}, 2, nil},
		{"and again", []error{retry, retry, nil}, 3, nil},
		{"and no more than the waits", []error{retry, retry, retry, nil}, 3, retry},
		{"a refusal after one that can pass ends it", []error{retry, refused, nil}, 2, refused},
		{"a new token is sent with", []error{newToken, nil}, 2, nil},
		{"and only once", []error{newToken, newToken, nil}, 2, newToken},
		{"a new token, then a busy service", []error{newToken, retry, nil}, 3, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sent := 0
			attempts, err := Retry(t.Context(), nil, waits, func() error { sent++; return tt.answers[sent-1] })
			require.Equal(t, tt.attempts, attempts)
			require.Equal(t, tt.attempts, sent)
			require.Equal(t, tt.err, err)
		})
	}
}

// A push waits its wait, or as long as the push service said if that is longer, and a new token waits for nothing
func TestRetryWaits(t *testing.T) {
	sends := func(first error) func() error {
		sent := 0
		return func() error { sent++; return []error{first, nil}[sent-1] }
	}
	start := time.Now()
	attempts, err := Retry(t.Context(), nil, []time.Duration{50 * time.Millisecond}, sends(&RetryError{Err: errors.New("busy")}))
	require.NoError(t, err)
	require.Equal(t, 2, attempts)
	require.GreaterOrEqual(t, time.Since(start), 50*time.Millisecond)

	start = time.Now()
	_, err = Retry(t.Context(), nil, []time.Duration{time.Millisecond}, sends(&RetryError{Err: errors.New("busy"), After: 60 * time.Millisecond}))
	require.NoError(t, err)
	require.GreaterOrEqual(t, time.Since(start), 60*time.Millisecond, "the push service's Retry-After is waited for")

	start = time.Now()
	_, err = Retry(t.Context(), nil, []time.Duration{time.Hour}, sends(&RetryError{Err: errors.New("old token"), NewToken: true}))
	require.NoError(t, err)
	require.Less(t, time.Since(start), time.Second)
}

// A push is not sent again once its time is over, when its wait would end after that, or once the server stops
func TestRetryStops(t *testing.T) {
	busy := &RetryError{Err: errors.New("busy")}
	always := func(sent *int) func() error { return func() error { *sent++; return busy } }

	// The push's time is long, so a slow runner does not take a send at once for one that waited until its time is over
	sent, start := 0, time.Now()
	timed, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	attempts, err := Retry(timed, nil, []time.Duration{time.Hour}, always(&sent))
	require.Equal(t, 1, attempts, "a wait that ends after the push's time is not waited")
	require.Equal(t, busy, err)
	require.Less(t, time.Since(start), time.Second)

	sent = 0
	timed, cancel = context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	attempts, _ = Retry(timed, nil, []time.Duration{40 * time.Millisecond, 40 * time.Millisecond, 40 * time.Millisecond, 40 * time.Millisecond}, always(&sent))
	require.LessOrEqual(t, attempts, 3)
	require.Less(t, time.Since(start), time.Second)

	sent = 0
	gone, cancel := context.WithCancel(t.Context())
	attempts, _ = Retry(gone, nil, []time.Duration{0}, func() error { cancel(); return busy })
	require.Equal(t, 1, attempts, "a push whose context is done is not sent again")

	sent, start = 0, time.Now()
	stop := make(chan struct{})
	time.AfterFunc(20*time.Millisecond, func() { close(stop) })
	attempts, err = Retry(t.Context(), stop, []time.Duration{time.Hour}, always(&sent))
	require.Equal(t, 1, attempts)
	require.Equal(t, busy, err)
	require.Less(t, time.Since(start), time.Second, "the wait ends as the server stops")
}

// A busy push service's Retry-After, in seconds, is how long its RetryError says to wait
func TestRefusalReadsRetryAfter(t *testing.T) {
	refused := errors.New("refused")
	resp := &http.Response{StatusCode: http.StatusTooManyRequests, Header: http.Header{"Retry-After": {"7"}}}
	retry, ok := errors.AsType[*RetryError](refusal(resp, refused))
	require.True(t, ok)
	require.Equal(t, 7*time.Second, retry.After)
	require.ErrorIs(t, retry, refused)
	require.Equal(t, "refused", retry.Error())

	resp.Header.Set("Retry-After", "Wed, 21 Oct 2026 07:28:00 GMT")
	retry, _ = errors.AsType[*RetryError](refusal(resp, refused))
	require.Zero(t, retry.After, "a date is not read: the push waits its own wait")

	resp.StatusCode = http.StatusBadRequest
	require.Equal(t, refused, refusal(resp, refused))
}
