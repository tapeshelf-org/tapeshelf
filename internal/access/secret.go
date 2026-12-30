package access

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"net/netip"
	"regexp"
	"strings"
)

// NewSecret makes the secret of a token: TokenPrefix and 26 random characters, which is 130 bits.
func NewSecret() string { return TokenPrefix + rand.Text() }

// secretForm is the form of what NewSecret returns.
var secretForm = regexp.MustCompile(`^` + TokenPrefix + `[A-Z2-7]{26}$`)

// IsSecret says whether a text has the form of what NewSecret returns. It says nothing about whether
// there is such a token.
func IsSecret(text string) bool { return secretForm.MatchString(text) }

// TokenHash is what tapeshelf keeps of the secret of a token. It does not print itself, so it gets into
// no log and no error by mistake.
type TokenHash [sha256.Size]byte

// HashOf returns the hash of a secret.
func HashOf(secret string) TokenHash { return sha256.Sum256([]byte(secret)) }

func (TokenHash) String() string   { return "the hash of a token" }
func (TokenHash) GoString() string { return "access.TokenHash{…}" }

// Code returns a short text such as "K7QF-3MXA-P2TD", which people compare to see that two places mean the
// same token. It is 60 bits of a hash of the hash, so it does not tell anything of either. With less, somebody who
// knows a code could look for another secret with the same one.
func (h TokenHash) Code() string {
	sum := sha256.Sum256(append([]byte("tapeshelf code of a token\n"), h[:]...))
	text := base32.StdEncoding.EncodeToString(sum[:])
	return text[:4] + "-" + text[4:8] + "-" + text[8:12]
}

// Sender returns the address from which the request of ctx comes, for people who want to recognise a
// computer, and never for a decision about access. If the trusted proxy has passed the request on, by is
// the address of the proxy, and address is what the proxy says: the last entry of X-Forwarded-For, or "" without
// one. A proxy that does not write this header itself passes on whatever the other side has sent.
//
// Both are "" without a Gate, as in tests.
func Sender(ctx context.Context) (address, by string) {
	r, _ := ctx.Value(contextKey{}).(result)
	if r.gate == nil {
		return "", ""
	}
	from := peer(r.request)
	s, err := r.gate.settings(ctx)
	if err != nil || !s.Access.TrustedNetwork().Contains(from) {
		return textOf(from), ""
	}
	entries := strings.Split(strings.Join(r.request.Header.Values("X-Forwarded-For"), ","), ",")
	said := strings.TrimSpace(entries[len(entries)-1])
	client, err := netip.ParseAddr(said)
	if err != nil {
		return "", textOf(from)
	}
	return textOf(client.Unmap().WithZone("")), textOf(from)
}

func textOf(a netip.Addr) string {
	if !a.IsValid() {
		return ""
	}
	return a.String()
}
