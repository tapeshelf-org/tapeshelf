package browser

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/chromedp/chromedp"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
)

// The protection against other websites depends on what a real browser sends. The
// other website here differs only in its port.
func TestOnlyOurOwnPagesCanSendForms(t *testing.T) {
	t.Parallel()
	const form = `<form method="post" action="%s/act"><button>go</button></form>`
	tapeshelf := serve(t, newGate(t).Middleware(document(fmt.Sprintf(form, ""), func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		result := "accepted"
		if err := access.Check(r.Context(), access.Admin); err != nil {
			w.WriteHeader(http.StatusUnauthorized)
			result = "refused"
		}
		fmt.Fprintf(w, `<link rel="icon" href="data:,"><p id="%s">%[1]s</p>`, result)
	})))
	send := func(url, result string) *page {
		p := open(t, url)
		p.do("send the form", chromedp.Click(chromedp.CSS("button")))
		p.do("wait until it is "+result, chromedp.WaitVisible(chromedp.CSS("#"+result)))
		return p
	}
	send(tapeshelf, "accepted")
	send(serve(t, document(fmt.Sprintf(form, tapeshelf), http.NotFound)), "refused").expect("/act: status 401")

	framed := open(t, serve(t, document(`<iframe src="`+tapeshelf+`"></iframe>`, http.NotFound)))
	framed.expect("net::ERR_BLOCKED_BY_RESPONSE")
	framed.allow("X-Frame-Options") // the reason; Chromium 156 of Debian writes it, Chrome 159 of macOS does not
}
