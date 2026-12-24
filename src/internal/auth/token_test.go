package auth

import (
	"errors"
	"testing"
	"time"

	"kindell_send_tg_bot/src/internal/config"
)

func TestRegistrationToken(t *testing.T) {
	start := time.Unix(1000, 0)
	now := start
	var cfg config.Config
	cfg.Auth.SigningKey = "test-only-0123456789abcdef0123456789abcdef"
	s, err := newTokens(cfg)
	if err != nil {
		t.Fatal(err)
	}
	s.now = func() time.Time { return now }
	token, err := s.Issue(42, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, raw string
		id        int64
		offset    time.Duration
		want      error
	}{
		{"valid", token, 42, time.Minute - time.Nanosecond, nil},
		{"wrong user", token, 43, 0, ErrWrongUser},
		{"changed token", token + "a", 42, 0, ErrInvalid},
		{"at expiry", token, 42, time.Minute, ErrExpired},
		{"after expiry", token, 42, time.Hour, ErrExpired},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now = start.Add(tc.offset)
			if got := s.Verify(tc.raw, tc.id); !errors.Is(got, tc.want) {
				t.Errorf("got %v, want %v", got, tc.want)
			}
		})
	}
	for _, args := range []struct {
		id  int64
		ttl time.Duration
	}{{0, time.Minute}, {42, 0}, {42, -time.Minute}} {
		if _, err := s.Issue(args.id, args.ttl); err == nil {
			t.Error("accepted invalid token parameters")
		}
	}
}
