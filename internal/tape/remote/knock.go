package remote

import (
	"cmp"
	"crypto/rand"
	"net/netip"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/fault"
)

// ComputerHeader is the header in which an Agent says the name of its computer, before it has a connection. An
// agent from before it sends none.
const ComputerHeader = "Tapeshelf-Computer"

// The limits for the computers that knock. Everybody who reaches tapeshelf can knock, also through a proxy
// from the internet, because a request with a token needs no sign-in there.
const (
	// knockLife is how long a computer stays in the list after its last try. An Agent tries at least once a minute.
	knockLife = 5 * time.Minute
	// mostKnocks is how many computers are in the list, and mostFrom how many of them from one address.
	mostKnocks, mostFrom = 8, 3
	// longestClaim is how many characters are kept of what a computer says about itself.
	longestClaim = 64
)

// Knock is a computer that has asked for a connection with a token that is not valid here. A person who
// recognises it can accept it; see "A computer that knocks" in docs/drive-agent.md.
//
// Nothing of it is certain, except the times and the Code: the computer says its name and its program itself.
type Knock struct {
	// ID is for exactly what is here. If the computer comes from another address or says something else about
	// itself, it is another one, and the old one means nothing any more.
	ID string
	// Name is what the computer calls itself, or "" from an older agent.
	Name, Program string
	// From is the address, without a port. If the request came through the trusted proxy, Proxy is the
	// address of that, and From what the proxy says, or "".
	From, Proxy string
	// Before is another address from which the same token has come within the life of this entry, or "".
	Before string
	// Code is that of the token; see access.TokenHash.Code.
	Code string
	// First and Last are the first and the last try.
	First, Last time.Time
	// Revoked is when the token was revoked here. It is zero if tapeshelf has never seen the token.
	Revoked time.Time
	// Accepted is when somebody has accepted the computer, which has not connected since.
	Accepted time.Time
	// Token is the name of the token, if it was revoked or accepted.
	Token string
}

// CanBeAccepted says that the computer waits for somebody to accept it. One whose token was revoked needs
// a new token, and one that was accepted connects by itself.
func (k Knock) CanBeAccepted() bool { return k.Revoked.IsZero() && k.Accepted.IsZero() }

// knocking is a Knock with what nobody outside has to know.
type knocking struct {
	Knock
	hash access.TokenHash
	told time.Time // when the log and the pages have heard of a refusal the last time
}

// Stranger is what is known of a token that is not valid.
type Stranger struct {
	Hash access.TokenHash
	// Revoked is when it was revoked here, or zero, and Token the name that it had.
	Revoked time.Time
	Token   string
}

// Knock notes that a computer has asked for a connection with a token that is not valid, and returns the
// refusal. One that is in the list already keeps its line; a new one gets a line only if there is room,
// so nobody can push away a line that a person is looking at.
func (h *Hub) Knock(a Arrival, s Stranger) error {
	now := time.Now()
	k := Knock{
		Name: claim(a.Computer), Program: claim(a.Program), From: a.Sender, Proxy: a.Proxy, Code: s.Hash.Code(),
		First: now, Last: now, Revoked: s.Revoked, Token: s.Token,
	}
	if k.From == "" && k.Proxy == "" {
		k.From = a.From
		if from, err := netip.ParseAddrPort(a.From); err == nil {
			k.From = from.Addr().Unmap().WithZone("").String()
		}
	}
	h.mu.Lock()
	told := h.note(k, s.Hash)
	listed := told != nil
	if !listed {
		told = &h.crowded
	}
	// A flood fills neither the log nor the pages, also one with a token that has a line. If something about
	// that changes within the minute, an open page has the old ID, with which nobody accepts anything.
	quiet := now.Sub(*told) < time.Minute
	if !quiet {
		*told = now
	}
	h.mu.Unlock()

	// The agent logs these sentences, also one from before the code. They say the same at each try, because
	// it logs only what is new.
	var err *fault.Error
	switch {
	case !s.Revoked.IsZero():
		err = fault.New(fault.Unauthorized, "The token of this computer was revoked in tapeshelf on %s. Make a new one in Settings › Access & API.", s.Revoked.Format(time.DateOnly))
	case !listed:
		err = fault.New(fault.Unauthorized, "tapeshelf does not know the token of this computer, and shows no more computers like it for now. Make a new token in Settings › Access & API.")
	default:
		err = fault.New(fault.Unauthorized, "tapeshelf does not know the token of this computer, which has the code %s. Somebody can accept the computer on the page Drives. If tapeshelf shows the same code there, it is this one.", k.Code)
	}
	if !quiet {
		h.refuse(Event{From: a.From, Code: err.Code, Reason: err.Message, TokenCode: k.Code}, err)
	}
	return err
}

// claim is what a computer says about itself, on one line that is not too long.
func claim(text string) string {
	runes := []rune(strings.TrimSpace(strings.Map(func(r rune) rune {
		if !unicode.IsPrint(r) {
			return -1
		}
		return r
	}, strings.ToValidUTF8(text, ""))))
	return strings.TrimSpace(string(runes[:min(len(runes), longestClaim)]))
}

// note puts a knock into the list, or renews its line. It returns knocking.told of the line, or nil if there
// is no room. It needs mu, and so does the use of what it returns.
func (h *Hub) note(k Knock, hash access.TokenHash) (told *time.Time) {
	h.forget(k.Last)
	if i := slices.IndexFunc(h.knocks, func(o knocking) bool { return o.hash == hash }); i >= 0 {
		old := &h.knocks[i]
		if !old.Accepted.IsZero() && k.Revoked.IsZero() {
			return &old.told // this request was judged a moment before somebody accepted the computer
		}
		k.ID, k.First, k.Before = old.ID, old.First, old.Before
		if where(old.Knock) != where(k) {
			k.Before = where(old.Knock)
		}
		if where(old.Knock) != where(k) || old.Name != k.Name || old.Program != k.Program || !old.Revoked.Equal(k.Revoked) {
			k.ID = newKnockID()
		}
		old.Knock = k
		return &old.told
	}
	same := 0
	for _, o := range h.knocks {
		if network(o.Knock) == network(k) {
			same++
		}
	}
	if len(h.knocks) >= mostKnocks || same >= mostFrom {
		return nil
	}
	k.ID = newKnockID()
	h.knocks = append(h.knocks, knocking{Knock: k, hash: hash})
	if h.fading == nil && h.ctx.Err() == nil {
		h.fading = time.AfterFunc(knockLife, h.fade)
	}
	return &h.knocks[len(h.knocks)-1].told
}

func newKnockID() string { return "knock_" + strings.ToLower(rand.Text()[:12]) }

func where(k Knock) string { return cmp.Or(k.From, k.Proxy) }

// network is what counts as one address: with IPv6, a home has 2^64 of them.
func network(k Knock) string {
	a, err := netip.ParseAddr(where(k))
	if err != nil || a.Is4() {
		return where(k)
	}
	p, _ := a.Prefix(64)
	return p.String()
}

// forget removes the computers that do not knock any more. It needs mu.
func (h *Hub) forget(now time.Time) (gone bool) {
	n := len(h.knocks)
	h.knocks = slices.DeleteFunc(h.knocks, func(k knocking) bool { return now.Sub(k.last()) >= knockLife })
	return len(h.knocks) < n
}

// last is when something has happened to it.
func (k knocking) last() time.Time {
	if k.Accepted.After(k.Last) {
		return k.Accepted
	}
	return k.Last
}

// fade runs when the first line can be too old, so that it goes from an open page too.
func (h *Hub) fade() {
	now := time.Now()
	h.mu.Lock()
	h.fading = nil
	gone := h.forget(now)
	if len(h.knocks) > 0 && h.ctx.Err() == nil {
		next := knockLife
		for _, k := range h.knocks {
			next = min(next, k.last().Add(knockLife).Sub(now))
		}
		h.fading = time.AfterFunc(next, h.fade)
	}
	h.mu.Unlock()
	if gone {
		h.changed()
	}
}

// Knocking returns the computer with the ID, which a person wants to accept, and the hash of its token. The
// error is a fault.NotFound if there is no such one any more, also if it has changed since the page
// showed it, and a fault.Conflict if it cannot be accepted.
func (h *Hub) Knocking(id string) (Knock, access.TokenHash, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.forget(time.Now())
	i := slices.IndexFunc(h.knocks, func(k knocking) bool { return k.ID == id })
	if i < 0 {
		return Knock{}, access.TokenHash{}, fault.New(fault.NotFound, "This computer does not try to connect any more, or something about it has changed. Nothing was accepted. Look at what is there now.")
	}
	k := h.knocks[i]
	switch {
	case !k.Revoked.IsZero():
		return k.Knock, access.TokenHash{}, fault.New(fault.Conflict, "The token of this computer was revoked, so it cannot be accepted. Make a new one for it.")
	case !k.Accepted.IsZero():
		return k.Knock, access.TokenHash{}, fault.New(fault.Conflict, "This computer is accepted already. It connects by itself within about a minute.")
	}
	return k.Knock, k.hash, nil
}

// Accepted notes that the token with this hash is valid now, and has the name.
func (h *Hub) Accepted(hash access.TokenHash, token string) {
	h.mu.Lock()
	for i := range h.knocks {
		if k := &h.knocks[i]; k.hash == hash {
			k.Accepted, k.Token = time.Now(), token
		}
	}
	if slices.ContainsFunc(h.agents, func(c *connected) bool { return c.Name == token }) {
		h.arrivedWith(token) // it was faster
	}
	// The connection that follows then ends the last refusal; it is of a token with this name.
	if h.refused != nil && h.refused.TokenCode == hash.Code() {
		e := *h.refused
		e.Name = token
		h.refused = &e
	}
	h.mu.Unlock()
	h.changed()
	h.o.Log.Info("somebody has accepted a computer with tape drives that knocked", "token", token, "code", hash.Code())
}

// arrivedWith removes the line of a computer that somebody has accepted, as soon as it comes with its token.
// It needs mu.
func (h *Hub) arrivedWith(token string) {
	h.knocks = slices.DeleteFunc(h.knocks, func(k knocking) bool { return !k.Accepted.IsZero() && k.Token == token })
}

// listKnocks returns the computers that knock, in the order in which they came. It needs mu.
func (h *Hub) listKnocks() []Knock {
	h.forget(time.Now())
	var all []Knock
	for _, k := range h.knocks {
		all = append(all, k.Knock)
	}
	return all
}
