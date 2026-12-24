// Package diagnostic preserves external error chains while keeping sensitive
// protocol data out of their printable representation.
package diagnostic

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"syscall"
)

type described struct {
	message string
	cause   error
}

func (e described) Error() string { return e.message }
func (e described) Unwrap() error { return e.cause }

func Describe(message string, cause error) error { return described{message, cause} }

// NetworkReason extracts diagnostics without rendering URLs or server responses.
func NetworkReason(err error) string {
	switch {
	case errors.Is(err, context.Canceled):
		return "context canceled"
	case errors.Is(err, context.DeadlineExceeded):
		return "deadline exceeded"
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		return "connection closed by peer"
	}
	if timeout, ok := errors.AsType[net.Error](err); ok && timeout.Timeout() {
		return "network timeout"
	}
	if dns, ok := errors.AsType[*net.DNSError](err); ok {
		if dns.IsNotFound {
			return "DNS name not found"
		}
		return "DNS lookup failed"
	}
	if errno, ok := errors.AsType[syscall.Errno](err); ok {
		return errno.Error()
	}
	if _, ok := errors.AsType[x509.UnknownAuthorityError](err); ok {
		return "TLS certificate signed by unknown authority"
	}
	if _, ok := errors.AsType[x509.HostnameError](err); ok {
		return "TLS certificate hostname mismatch"
	}
	if cert, ok := errors.AsType[x509.CertificateInvalidError](err); ok {
		return fmt.Sprintf("invalid TLS certificate (reason %d)", cert.Reason)
	}
	if _, ok := errors.AsType[*tls.CertificateVerificationError](err); ok {
		return "TLS certificate verification failed"
	}
	if _, ok := errors.AsType[tls.RecordHeaderError](err); ok {
		return "invalid TLS record"
	}
	return ""
}

// Close preserves both the operation error and a later close failure.
func Close(closer io.Closer, operation string, result *error) {
	if err := closer.Close(); err != nil {
		*result = errors.Join(*result, fmt.Errorf("%s: %w", operation, err))
	}
}
