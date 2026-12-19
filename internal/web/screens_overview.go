package web

import (
	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/copy"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/layout"
)

// The page has three forms: everyday use, the first day after the setup, and a banner
// for a new drive.
func overviewScreens(s *site) {
	s.mux.HandleFunc("GET /{$}", access.Read, s.soon.Section(layout.Overview, copy.Overview))
}
