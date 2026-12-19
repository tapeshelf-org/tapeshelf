package notify

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/textproto"
	"syscall"
)

// problem is an error that is written for the user already.
type problem string

func (p problem) Error() string { return string(p) }

// hints are complete sentences that depend on the channel.
type hints struct {
	sent    string // what to check if an accepted message does not arrive
	address string // after an answer that no such service would give
	signIn  string // when the service refuses the credentials
	noTLS   string // when the service does not speak TLS
}

// refused is an answer with an HTTP status of 400 or more.
type refused struct{ status int }

func (e refused) Error() string { return fmt.Sprint("status ", e.status) }

// redirected is an answer with an HTTP status from 300 to 399.
type redirected struct{ to string } // the other server, if it is another one

func (e redirected) Error() string { return "redirected to " + e.to }

// explain says what went wrong and what to check. It uses the type of err and
// never its text, which can have a secret in it.
func explain(err error, to service) problem {
	say := func(format string, args ...any) problem {
		return problem(to.name + " " + fmt.Sprintf(format, args...))
	}
	var (
		status     refused
		redirect   redirected
		mailStatus *textproto.Error
		notFound   *net.DNSError
		errno      syscall.Errno
		authority  x509.UnknownAuthorityError
		otherName  x509.HostnameError
		invalid    x509.CertificateInvalidError
		untrusted  *tls.CertificateVerificationError
		noTLS      tls.RecordHeaderError
	)
	switch {
	case errors.Is(err, errStopping):
		return say("did not get the message, because tapeshelf is stopping.")
	case errors.Is(err, context.Canceled):
		return say("did not get the message, because the request was cancelled.")
	case errors.Is(err, context.DeadlineExceeded):
		return say("did not answer within %d seconds. Check the address and the port, and whether a firewall is in between.", int(limit.Seconds()))

	case errors.As(err, &redirect):
		where := "another address"
		if redirect.to != "" && to.public {
			where = redirect.to
		}
		return say("redirects to %s. tapeshelf does not follow, so that no token gets there. "+
			"Set the final address, or let tapeshelf through if that is a sign-in page.", where)
	case errors.As(err, &status):
		return explainStatus(status.status, to, say)
	case errors.Is(err, errNotAccepted):
		return say("has answered, but has not accepted the message. %s Another program or a sign-in page may be at this address.", to.hints.address)
	case errors.As(err, &mailStatus):
		return explainMailStatus(mailStatus.Code, to, say)
	case innermost(err).Error() == "unencrypted connection": // a constant of net/smtp and shoutrrr
		return say("offers no encryption, so the password was not sent.")

	case errors.As(err, &notFound):
		return say("was not found. Check the name of the server, and whether the DNS server of this machine knows it.")
	case errors.Is(err, syscall.ECONNREFUSED):
		return say("has refused the connection. Check the port, and whether the service is running.")
	case errors.As(err, &authority):
		return say("has a certificate from an authority that is not known here. If it is your own one, put its certificate into a directory, " +
			"mount that into the container, and name it in the variable SSL_CERT_DIR.")
	case errors.As(err, &otherName):
		return say("has a certificate for another name. Use the name from the certificate in the address.")
	case errors.As(err, &invalid) && invalid.Reason == x509.Expired:
		return say("has a certificate that has expired or is not valid yet. Renew it, and check the clock of this machine.")
	case errors.As(err, &untrusted):
		return say("has a certificate that is not valid.")
	case errors.As(err, &noTLS), errors.Is(err, http.ErrSchemeMismatch):
		return say("does not speak TLS on this port. %s", to.hints.noTLS)
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF), errors.Is(err, syscall.ECONNRESET), errors.Is(err, syscall.EPIPE):
		return say("has closed the connection without an answer. %s", to.hints.address)
	case errors.As(err, &errno): // its text is a constant
		return say("cannot be reached: %s.", errno.Error())
	}
	return say("did not get the message, for a reason that tapeshelf does not know (%T). %s", innermost(err), to.hints.address)
}

func explainStatus(status int, to service, say func(string, ...any) problem) problem {
	switch {
	case status == http.StatusUnauthorized:
		return say("has refused the sign-in (status 401). %s", to.hints.signIn)
	case status == http.StatusForbidden:
		return say("does not allow this message (status 403). %s", to.hints.signIn)
	case status == http.StatusNotFound:
		return say("does not know the address (status 404). %s", to.hints.address)
	case status == http.StatusRequestEntityTooLarge:
		return say("has refused the message because it is too long (status 413).")
	case status == http.StatusTooManyRequests:
		return say("has had too many messages (status 429). Try again later.")
	case status >= http.StatusInternalServerError:
		return say("has a problem of its own (status %d). Try again later, or look into its log.", status)
	}
	return say("has refused the message (status %d). %s", status, to.hints.address)
}

func explainMailStatus(status int, to service, say func(string, ...any) problem) problem {
	switch status {
	case 530, 534, 535, 538:
		return say("has refused the sign-in (status %d). %s", status, to.hints.signIn)
	}
	if status < 500 {
		return say("does not take the message now (status %d). Try again in a few minutes.", status)
	}
	return say("has refused the message (status %d). %s", status, to.hints.address)
}

// innermost returns the error at the end of the chain. Only its type is shown.
func innermost(err error) error {
	for {
		next := errors.Unwrap(err)
		if next == nil {
			return err
		}
		err = next
	}
}
