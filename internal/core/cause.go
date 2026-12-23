package core

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net"
	"net/http"
	"syscall"

	"github.com/WPTK-org/better-acars-processor/v3/internal/llmauth"
)

// The causes of a failed send or connection test, as the interface shows them
// ("cause" in the API). A failure with none of them has no cause.
const (
	// CauseUnreachable is no connection: a name that does not resolve, a refused
	// or reset connection, a certificate that is not accepted.
	CauseUnreachable = "unreachable"
	// CauseRefused is the service refusing the key or the sign-in (401, 403).
	CauseRefused = "refused"
	// CauseModel is the service not knowing the model.
	CauseModel = "model"
	// CauseTimeout is no answer in time.
	CauseTimeout = "timeout"
	// CauseSignIn is the program not being signed in to the service.
	CauseSignIn = "signin"
	// CausePrivate is an address the program does not send to.
	CausePrivate = "private"
	// CauseLeaves is message text a step may not send to an address off this
	// machine and its private networks, until the step allows it.
	CauseLeaves = "leaves"
)

// causedError is an error with a cause set where it was made. Its line is the
// line of the error it wraps.
type causedError struct {
	err   error
	cause string
}

func (e causedError) Error() string { return e.err.Error() }
func (e causedError) Unwrap() error { return e.err }

// WithCause sets the cause of err, for a place that knows it better than the
// type of the error does. It does not change the line of err.
func WithCause(err error, cause string) error {
	if err == nil {
		return nil
	}
	return causedError{err, cause}
}

// CauseOf is the cause of err, decided from its type or its status and never
// from its words, or empty when it cannot tell.
func CauseOf(err error) string {
	if err == nil {
		return ""
	}
	var set causedError
	var status *StatusError
	var network net.Error
	var dns *net.DNSError
	var operation *net.OpError
	var record tls.RecordHeaderError
	var verify *tls.CertificateVerificationError
	var unknownAuthority x509.UnknownAuthorityError
	var invalid x509.CertificateInvalidError
	var hostname x509.HostnameError
	switch {
	case errors.As(err, &set):
		return set.cause
	case errors.Is(err, ErrBlockedAddress):
		return CausePrivate
	case errors.Is(err, ErrLeavesMachine):
		return CauseLeaves
	case errors.Is(err, context.Canceled):
		// Restart or Apply stopped the call: nothing is wrong with the address.
		return ""
	case errors.Is(err, llmauth.ErrNotSignedIn):
		return CauseSignIn
	case errors.As(err, &status):
		if status.Code == http.StatusUnauthorized || status.Code == http.StatusForbidden {
			return CauseRefused
		}
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &network) && network.Timeout():
		return CauseTimeout
	case errors.As(err, &dns), errors.As(err, &operation), errors.As(err, &record), errors.As(err, &verify),
		errors.As(err, &unknownAuthority), errors.As(err, &invalid), errors.As(err, &hostname),
		errors.Is(err, syscall.ECONNREFUSED), errors.Is(err, syscall.ECONNRESET):
		return CauseUnreachable
	}
	return ""
}
