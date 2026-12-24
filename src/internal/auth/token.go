package auth

import (
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"kindell_send_tg_bot/src/internal/config"
	"kindell_send_tg_bot/src/internal/diagnostic"
)

type Tokens struct {
	key []byte
	now func() time.Time
}

var (
	ErrExpired   = errors.New("token expired")
	ErrWrongUser = errors.New("token issued for a different user")
	ErrInvalid   = errors.New("invalid token")
)

func newTokens(cfg config.Config) (*Tokens, error) {
	if len(cfg.Auth.SigningKey) < 32 {
		return nil, errors.New("auth.signing_key must contain at least 32 bytes")
	}
	return &Tokens{key: []byte(cfg.Auth.SigningKey), now: time.Now}, nil
}

func (s *Tokens) Issue(userID int64, ttl time.Duration) (string, error) {
	if userID <= 0 {
		return "", errors.New("telegram-id must be positive")
	}
	if ttl <= 0 {
		return "", errors.New("ttl must be positive")
	}
	now := s.now()
	expires := jwt.NewNumericDate(now.Add(ttl))
	if !expires.After(now) {
		return "", errors.New("ttl is too short for a token with second precision")
	}
	claims := jwt.RegisteredClaims{
		Subject:   strconv.FormatInt(userID, 10),
		ExpiresAt: expires,
	}
	return jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString(s.key)
}

func (s *Tokens) Verify(raw string, userID int64) error {
	_, err := jwt.ParseWithClaims(raw, &jwt.RegisteredClaims{}, func(*jwt.Token) (any, error) { return s.key, nil },
		jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}), jwt.WithExpirationRequired(),
		jwt.WithSubject(strconv.FormatInt(userID, 10)), jwt.WithTimeFunc(s.now))
	switch {
	case err == nil:
		return nil
	case errors.Is(err, jwt.ErrTokenExpired):
		return diagnostic.Describe(ErrExpired.Error(), errors.Join(ErrExpired, err))
	case errors.Is(err, jwt.ErrTokenInvalidSubject):
		return diagnostic.Describe(ErrWrongUser.Error(), errors.Join(ErrWrongUser, err))
	default:
		for _, cause := range []error{jwt.ErrTokenMalformed, jwt.ErrTokenSignatureInvalid, jwt.ErrTokenRequiredClaimMissing, jwt.ErrTokenUnverifiable} {
			if errors.Is(err, cause) {
				return diagnostic.Describe(fmt.Sprintf("%v: %v", ErrInvalid, cause), errors.Join(ErrInvalid, err))
			}
		}
		return diagnostic.Describe(ErrInvalid.Error(), errors.Join(ErrInvalid, err))
	}
}
