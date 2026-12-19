package refused

import (
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/test/golden"
)

func TestMain(m *testing.M) { golden.Main(m) }

func TestPage(t *testing.T) {
	golden.Check(t, "page", Page("Sign in through the reverse proxy, or send an API token."))
}
