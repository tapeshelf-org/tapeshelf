package web

import (
	"github.com/mikolajmikolajczyk/tapeshelf/internal/access"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/pages/labels"
)

// The real application can do everything on this page, so it needs no placeholder.
var _ labels.App = (*app.App)(nil)

func labelScreens(s *site) {
	if a, ok := appFor[labels.App](s); ok {
		p := labels.New(s.render, s.live, a)
		s.mux.HandleFunc("GET /labels", access.Read, p.Page)
		s.mux.HandleFunc("PUT /labels/layouts/{kind}", access.Manage, p.SetLayout)
		s.mux.HandleFunc("PUT /labels/case-form", access.Manage, p.SetCaseForm)
		s.mux.HandleFunc("POST /labels/pdf", access.Manage, p.Print)
		s.mux.HandleFunc("POST /labels/test-print", access.Read, p.TestPrint)
		// After an error, the browser shows the page under the address of the form. It
		// must load there too.
		s.mux.HandleFunc("GET /labels/pdf", access.Read, p.Page)
		s.mux.HandleFunc("GET /labels/test-print", access.Read, p.Page)
	}
}
