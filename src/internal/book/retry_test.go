package book

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"kindell_send_tg_bot/src/internal/config"
)

func TestFetchBackoffAndTimeout(t *testing.T) {
	f, err := os.Create(filepath.Join(t.TempDir(), "partial"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	synctest.Test(t, func(t *testing.T) {
		previousEnd := time.Now()
		pauses := []time.Duration{0, 1, 2, 4, 8, 16, 32, 60}
		policy := config.Download{MaxAttempts: 20, AttemptTimeout: time.Minute, InitialBackoff: time.Second, MaxBackoff: time.Minute}
		var attempts int
		_, err := Fetch(t.Context(), f, policy, slog.New(slog.DiscardHandler), func(ctx context.Context, _ io.Writer) (int64, error) {
			wantPause := pauses[min(attempts, len(pauses)-1)] * time.Second
			if elapsed := time.Since(previousEnd); elapsed != wantPause {
				t.Fatalf("pause before attempt %d: got %s, want %s", attempts+1, elapsed, wantPause)
			}
			attempts++
			started := time.Now()
			<-ctx.Done()
			previousEnd = time.Now()
			if elapsed := previousEnd.Sub(started); elapsed != policy.AttemptTimeout {
				t.Fatalf("attempt %d lasted %s", attempts, elapsed)
			}
			return 0, ctx.Err()
		})
		if !errors.Is(err, context.DeadlineExceeded) || attempts != 20 {
			t.Fatalf("attempts=%d err=%v", attempts, err)
		}
	})
}

func TestCancelDownloadDuringBackoff(t *testing.T) {
	f, err := os.Create(filepath.Join(t.TempDir(), "partial"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		time.AfterFunc(time.Second, cancel)
		policy := config.Download{MaxAttempts: 3, AttemptTimeout: time.Minute, InitialBackoff: time.Minute, MaxBackoff: time.Minute}
		var attempts int
		_, err := Fetch(ctx, f, policy, slog.New(slog.DiscardHandler), func(context.Context, io.Writer) (int64, error) {
			attempts++
			return 0, io.ErrUnexpectedEOF
		})
		if !errors.Is(err, context.Canceled) || attempts != 1 {
			t.Fatalf("attempts=%d err=%v", attempts, err)
		}
	})
}

func TestHTTPRetryDelay(t *testing.T) {
	for _, tc := range []struct {
		code   int
		header string
		retry  bool
		delay  time.Duration
	}{
		{503, "", true, time.Second},
		{429, "4", true, 4 * time.Second},
		{429, "61", false, 0},
		{502, "invalid", true, time.Second},
		{404, "", false, 0},
		{407, "", false, 0},
	} {
		h := http.Header{}
		h.Set("Retry-After", tc.header)
		err := HTTPError(&http.Response{StatusCode: tc.code, Header: h})
		delay, retry := retryDelay(err, time.Second, time.Minute)
		if retry != tc.retry || (retry && delay != tc.delay) {
			t.Fatalf("HTTP %d Retry-After=%q: retry=%v delay=%s", tc.code, tc.header, retry, delay)
		}
	}
}
