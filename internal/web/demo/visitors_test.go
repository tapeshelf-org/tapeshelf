package demo

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

const addressHeader = "Fly-Client-IP"

// from returns a function that asks for a page as often as it says, from an address, and
// returns the last answer.
func from(h http.Handler) func(address string, times int, path string) *httptest.ResponseRecorder {
	return func(address string, times int, path string) (last *httptest.ResponseRecorder) {
		for range times {
			r := httptest.NewRequest("GET", path, nil)
			if address != "" {
				r.Header.Set(addressHeader, address)
			}
			last = httptest.NewRecorder()
			h.ServeHTTP(last, r)
		}
		return last
	}
}

// requestFrom is quicker than from, for very many addresses.
func requestFrom(address string) *http.Request {
	r := &http.Request{Header: http.Header{}}
	r.Header.Set(addressHeader, address)
	return r
}

func page(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("a page")) }

func TestOneAddressMayNotAskWithoutEnd(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		get := from(Limited(http.HandlerFunc(page), nil, addressHeader))
		if rec := get("192.0.2.1", requestsAtOnce, "/"); rec.Code != http.StatusOK {
			t.Fatalf("the last request that is allowed: %d", rec.Code)
		}
		rec := get("192.0.2.1", 1, "/")
		if rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") != "60" || strings.TrimSpace(rec.Body.String()) != tooMany {
			t.Errorf("one more: %d, Retry-After %q: %s", rec.Code, rec.Header().Get("Retry-After"), rec.Body)
		}
		if rec := get("192.0.2.2", 1, "/"); rec.Code != http.StatusOK {
			t.Errorf("another address: %d", rec.Code)
		}
		for _, path := range []string{"/robots.txt", "/healthz"} {
			if rec := get("192.0.2.1", 1, path); rec.Code != http.StatusOK {
				t.Errorf("%s: %d", path, rec.Code)
			}
		}
		// Refusals do not count, so whoever waits as long as the answer says gets ten more.
		time.Sleep(time.Minute)
		if rec := get("192.0.2.1", 10, "/"); rec.Code != http.StatusOK {
			t.Errorf("the tenth after a minute: %d", rec.Code)
		}
		if rec := get("192.0.2.1", 1, "/"); rec.Code != http.StatusTooManyRequests {
			t.Errorf("the eleventh after a minute: %d", rec.Code)
		}
		// 600 in an hour, also for many people behind one address.
		time.Sleep(time.Hour)
		if rec := get("192.0.2.1", 600, "/"); rec.Code != http.StatusOK {
			t.Errorf("the last of an hour: %d", rec.Code)
		}
		if rec := get("192.0.2.1", 1, "/"); rec.Code != http.StatusTooManyRequests {
			t.Errorf("after those of an hour: %d", rec.Code)
		}
	})
}

// Whoever goes on asking gets the same slow and empty refusals as when the demo is closed.
func TestOneAddressIsRefusedSlowly(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		get := from(Limited(http.HandlerFunc(page), nil, addressHeader))
		get("192.0.2.1", requestsAtOnce+refusalsAtOnce, "/")
		asked := time.Now()
		rec := get("192.0.2.1", 1, "/")
		if rec.Code != http.StatusTooManyRequests || rec.Body.Len() != 0 || rec.Header().Get("Retry-After") != "60" || time.Since(asked) != refusalDelay {
			t.Errorf("%d after %s: %s", rec.Code, time.Since(asked), rec.Body)
		}
	})
}

func TestWhatOneAddressIs(t *testing.T) {
	for _, tt := range []struct {
		name, one, other string
		same             bool
	}{
		{"one IPv4 address", "192.0.2.1", "192.0.2.1", true},
		{"two IPv4 addresses", "192.0.2.1", "192.0.2.2", false},
		{"IPv4 written as IPv6", "192.0.2.1", "::ffff:192.0.2.1", true},
		{"the same /64", "2001:db8:1:2::1", "2001:db8:1:2:ffff::9", true},
		{"another /64", "2001:db8:1:2::1", "2001:db8:1:3::1", false},
		{"IPv4 and IPv6", "192.0.2.1", "2001:db8:1:2::1", false},
		{"none and nonsense", "", "somebody", true},
		{"none and an address", "", "192.0.2.1", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				get := from(Limited(http.HandlerFunc(page), nil, addressHeader))
				get(tt.one, requestsAtOnce, "/")
				want := http.StatusOK
				if tt.same {
					want = http.StatusTooManyRequests
				}
				if rec := get(tt.other, 1, "/"); rec.Code != want {
					t.Errorf("%d, want %d", rec.Code, want)
				}
			})
		})
	}
}

// Without a proxy that sets the header, everybody could write another address into it, or the
// address of somebody else.
func TestNoLimitForAnAddressThatNobodyVouchesFor(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		get := from(Limited(http.HandlerFunc(page), nil, ""))
		if rec := get("192.0.2.1", requestsAtOnce+1, "/"); rec.Code != http.StatusOK {
			t.Errorf("status %d", rec.Code)
		}
	})
}

// Many addresses at once neither fill the memory nor make the program forget who has asked for
// too much. What is new has to share, until there is room again.
func TestAFloodOfAddresses(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		v := newVisitors(addressHeader)
		admit := func(address string) bool {
			return v.admit(requestFrom(address))
		}
		for range requestsAtOnce {
			admit("192.0.2.1")
		}
		admitted := 0
		for i := range maxVisitors + 3*requestsAtOnce {
			if admit(fmt.Sprintf("2001:db8:%x:%x::1", i>>16, i&0xffff)) {
				admitted++
			}
		}
		if n := len(v.rested); n > maxVisitors+1 {
			t.Errorf("%d addresses are remembered", n)
		}
		if want := maxVisitors - 1 + requestsAtOnce; admitted != want {
			t.Errorf("%d requests of the flood were let in, want %d", admitted, want)
		}
		if admit("192.0.2.1") {
			t.Error("the flood has ended the limit of an address")
		}
		// Each address of the flood has asked once, so it is soon forgotten.
		time.Sleep(requestEvery)
		if !admit("198.51.100.1") || !admit("198.51.100.2") {
			t.Error("there is no room for new addresses after the flood")
		}
		if n := len(v.rested); n > 4 { // these two, 192.0.2.1 and what the flood shared
			t.Errorf("%d addresses are remembered after the flood", n)
		}
		for range 10 {
			admit("192.0.2.1")
		}
		if admit("192.0.2.1") {
			t.Error("the address may go on after the flood")
		}
	})
}

// An address is not kept for longer than it takes until it may ask as often as a new one.
func TestAddressesAreForgotten(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		v := newVisitors(addressHeader)
		get := func(address string) { v.admit(requestFrom(address)) }
		get("192.0.2.1")
		time.Sleep(time.Minute)
		get("192.0.2.2")
		if len(v.rested) != 1 {
			t.Errorf("%d addresses are remembered, want 1", len(v.rested))
		}
	})
}

// A robot that gets no answer, or an error, may take that for a permission.
func TestRobotsAreAskedToStayAway(t *testing.T) {
	onFakeClock(t, func(d *publicDemo) {
		d.start()
		check := func(when string) {
			t.Helper()
			rec := d.get("http://any.example.org/robots.txt")
			if rec.Code != http.StatusOK || rec.Body.String() != "User-agent: *\nDisallow: /\n" || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/plain") {
				t.Errorf("%s: %d %s", when, rec.Code, rec.Body)
			}
		}
		before := d.month.sent
		check("while the demo is open")
		if d.month.sent <= before {
			t.Error("the answer does not count")
		}
		d.month.count(monthLimit)
		check("while it is closed")
		for range refusalsAtOnce - 2 { // two answers are above
			d.get("/robots.txt")
		}
		asked := time.Now()
		if rec := d.get("/robots.txt"); rec.Code != http.StatusServiceUnavailable || rec.Body.Len() != 0 || time.Since(asked) != refusalDelay {
			t.Errorf("in a flood: %d after %s", rec.Code, time.Since(asked))
		}
		d.month.Close()
	})
}
