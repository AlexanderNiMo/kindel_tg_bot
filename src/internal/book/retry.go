package book

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net"
	"net/http"
	"os"
	"strconv"
	"syscall"
	"time"

	"kindell_send_tg_bot/src/internal/config"
)

type httpError struct {
	code       int
	retryAfter time.Duration
}

func (e httpError) Error() string { return fmt.Sprintf("HTTP %d", e.code) }

// HTTPError retains the status and Retry-After without exposing URLs or response bodies.
func HTTPError(resp *http.Response) error {
	e := httpError{code: resp.StatusCode}
	value := resp.Header.Get("Retry-After")
	if seconds, err := strconv.ParseUint(value, 10, 64); err == nil {
		if seconds > uint64(math.MaxInt64/int64(time.Second)) {
			e.retryAfter = time.Duration(math.MaxInt64)
		} else {
			e.retryAfter = time.Duration(seconds) * time.Second
		}
	} else if date, err := http.ParseTime(value); err == nil {
		e.retryAfter = time.Until(date)
	}
	return e
}

func retryDelay(err error, backoff, limit time.Duration) (time.Duration, bool) {
	if status, ok := errors.AsType[httpError](err); ok {
		switch status.code {
		case 408, 429, 500, 502, 503, 504:
			return max(backoff, status.retryAfter), status.retryAfter <= limit
		default:
			return 0, false
		}
	}
	if errors.Is(err, ErrTooLarge) || errors.Is(err, context.Canceled) {
		return 0, false
	}
	if dns, ok := errors.AsType[*net.DNSError](err); ok {
		return backoff, dns.IsTimeout || dns.IsTemporary
	}
	if network, ok := errors.AsType[net.Error](err); ok && network.Timeout() {
		return backoff, true
	}
	for _, transient := range []error{io.ErrUnexpectedEOF, io.EOF, syscall.ECONNRESET, syscall.ECONNREFUSED, syscall.EPIPE, syscall.ENETUNREACH, syscall.EHOSTUNREACH} {
		if errors.Is(err, transient) {
			return backoff, true
		}
	}
	return 0, false
}

// Fetch downloads to an empty temporary file. Each retry starts at byte zero.
func Fetch(ctx context.Context, dst *os.File, policy config.Download, logger *slog.Logger, fetch func(context.Context, io.Writer) (int64, error)) (int64, error) {
	backoff := policy.InitialBackoff
	for attempt := 1; ; attempt++ {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		if attempt > 1 {
			if err := dst.Truncate(0); err != nil {
				return 0, fmt.Errorf("truncate partial download: %w", err)
			}
			if _, err := dst.Seek(0, io.SeekStart); err != nil {
				return 0, fmt.Errorf("rewind partial download: %w", err)
			}
		}
		attemptCtx, cancel := context.WithTimeout(ctx, policy.AttemptTimeout)
		size, err := fetch(attemptCtx, dst)
		cancel()
		if err == nil {
			return size, nil
		}
		delay, retry := retryDelay(err, backoff, policy.MaxBackoff)
		if !retry || attempt >= policy.MaxAttempts || ctx.Err() != nil {
			return size, err
		}
		logger.WarnContext(ctx, "Retrying book download", "attempt", attempt, "max_attempts", policy.MaxAttempts,
			"retry_in", delay.String(), "bytes_received", size, "error", err)
		select {
		case <-ctx.Done():
			return size, fmt.Errorf("waiting to retry download: %w", ctx.Err())
		case <-time.After(delay):
		}
		backoff += min(backoff, policy.MaxBackoff-backoff)
	}
}
