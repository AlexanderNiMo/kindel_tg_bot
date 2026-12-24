package telegram

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"syscall"
	"testing"

	"github.com/go-telegram/bot"
)

func TestTelegramErrorPreservesCauseWithoutRequestData(t *testing.T) {
	const private = "private-test-value"
	for _, tc := range []struct {
		cause error
		want  string
	}{
		{&url.Error{Op: "Get", URL: "https://example.test/bot" + private, Err: syscall.ECONNREFUSED}, "connection refused"},
		{fmt.Errorf("response body %s: %w", private, &json.SyntaxError{Offset: 17}), "invalid JSON at byte 17"},
		{fmt.Errorf("%w: %s", bot.ErrorUnauthorized, private), "HTTP 401"},
		{&bot.TooManyRequestsError{Message: private, RetryAfter: 20}, "retry after 20 seconds"},
		{fmt.Errorf("error response from telegram for method getFile, 503 %s", private), "HTTP 503"},
	} {
		got := telegramError("getFile", tc.cause)
		if !errors.Is(got, tc.cause) || strings.Contains(got.Error(), private) || !strings.Contains(got.Error(), tc.want) || !strings.Contains(got.Error(), "getFile") {
			t.Fatalf("unexpected wrapped error: %v", got)
		}
	}
}
