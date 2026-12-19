package browser

import (
	"log/slog"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/app/fixture"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/demo"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"
)

// TestDemo checks that htmx finds the URLs of a scenario: of an action, and of the event
// stream, without which the notice about the connection would appear.
func TestDemo(t *testing.T) {
	t.Parallel()
	server := serve(t, behindGate(t, demo.New(slog.New(slog.DiscardHandler), false)))
	p := open(t, server+demo.URL(fixture.Migration, routes.Jobs()))
	p.expect("/demo/migration/jobs/57/pause: status 409")

	p.click("#jobs-running-card button")
	p.waitUntil("the card says that nothing happens",
		`document.querySelector("#jobs-running-card-error").textContent.includes("This is demo data, so nothing happens.")`)
	p.waitUntil("the stream is there", `document.querySelector("#shell-connection").hidden`)

	p.click(".demo-links li:first-child a")
	p.waitUntil("the same page in the other scenario",
		`location.pathname === "/demo/everyday/jobs" && document.querySelector(".demo-links [aria-current]").textContent === "Everyday"`)
}
