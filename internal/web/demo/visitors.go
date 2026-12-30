package demo

import (
	"encoding/binary"
	"net/http"
	"net/netip"
	"sync"
	"time"
)

// Each address may send requestsAtOnce, and after that one more every requestEvery, which is 600
// an hour. Everything counts, also scripts and pictures: a browser keeps them, and a program that
// does not could otherwise ask for them without end. Somebody who opens a page of every kind in
// all scenarios and then every page of Screens, one directly after the other, needs about 1,080.
const (
	requestsAtOnce = 1200
	requestEvery   = 6 * time.Second
)

// maxVisitors is how many addresses are remembered. An address is forgotten when it may send
// requestsAtOnce again, which is requestEvery later for each request. To have so many at a time
// takes more than 8,000 requests a second, all the time.
const maxVisitors = 50_000

// tooMany is the answer to an address that has sent too many requests, and tooManyWait what its
// header Retry-After says, in seconds. Ten requests are possible again by then.
const (
	tooMany     = "Your network has asked for very many pages of the demo. Try again in some minutes."
	tooManyWait = "60"
)

// visitors is how much each address has asked for. It is only in memory. It is safe for
// concurrent use.
type visitors struct {
	header string // that has the address
	begun  time.Time

	mu sync.Mutex
	// rested is when an address may send requestsAtOnce again, as the time since begun.
	rested map[network]time.Duration
	swept  time.Duration
}

// network is an IPv4 address, or the first half of an IPv6 address: a connection to the internet
// usually has all addresses with the same first half.
type network uint64

// others is for requests without an address, and for new addresses while there is no room. They
// share what one address may send, so that a flood of addresses does not end the limit.
const others network = 0

func newVisitors(header string) *visitors {
	return &visitors{header: header, begun: time.Now(), rested: map[network]time.Duration{}}
}

func (v *visitors) networkOf(r *http.Request) network {
	values := r.Header.Values(v.header)
	if len(values) != 1 {
		return others
	}
	ip, err := netip.ParseAddr(values[0])
	if err != nil {
		return others
	}
	if ip = ip.Unmap(); ip.Is4() {
		four := ip.As4()
		return network(0xffff<<32 | uint64(binary.BigEndian.Uint32(four[:]))) // no IPv6 address on the internet begins like this
	}
	six := ip.As16()
	return network(binary.BigEndian.Uint64(six[:8]))
}

// admit counts a request, and returns whether it is one too many. Such a request does not count,
// so whoever goes on asking still gets one answer every requestEvery.
func (v *visitors) admit(r *http.Request) bool {
	from := v.networkOf(r)
	v.mu.Lock()
	defer v.mu.Unlock()
	now := time.Since(v.begun)
	if since := now - v.swept; since >= time.Minute || since >= time.Second && len(v.rested) >= maxVisitors {
		v.swept = now
		for one, rested := range v.rested {
			if rested <= now {
				delete(v.rested, one)
			}
		}
	}
	if _, known := v.rested[from]; !known && len(v.rested) >= maxVisitors {
		from = others
	}
	rested := max(v.rested[from], now) + requestEvery
	if rested-now > requestsAtOnce*requestEvery {
		return false
	}
	v.rested[from] = rested
	return true
}
