package browser

import (
	"log/slog"
	"testing"

	"github.com/tapeshelf-org/tapeshelf/internal/app/fixture"
	"github.com/tapeshelf-org/tapeshelf/internal/web/demo"
	"github.com/tapeshelf-org/tapeshelf/internal/web/routes"
)

// TestDemo checks that htmx finds the URL of an action in a scenario, and that a page without
// an event stream does not take that for trouble with the connection.
func TestDemo(t *testing.T) {
	t.Parallel()
	server := serve(t, behindGate(t, demo.New(slog.New(slog.DiscardHandler), false)))
	p := open(t, server+demo.URL(fixture.Migration, routes.Jobs()))
	p.expect("/demo/migration/jobs/57/pause: status 409")

	p.click("#jobs-running-card button")
	p.waitUntil("the card says that nothing happens",
		`document.querySelector("#jobs-running-card-error").textContent.includes("This is demo data, so nothing happens.")`)
	p.waitUntil("nothing says that the connection is lost",
		`!document.body.hasAttribute("hx-sse:connect") && document.querySelector("#shell-connection").hidden`)

	p.click(".demo-links li:first-child a")
	p.waitUntil("the same page in the other scenario",
		`location.pathname === "/demo/everyday/jobs" && document.querySelector(".demo-links [aria-current]").textContent === "Everyday"`)
}
