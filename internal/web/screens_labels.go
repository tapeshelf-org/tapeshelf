package web

import (
	"github.com/tapeshelf-org/tapeshelf/internal/access"
	"github.com/tapeshelf-org/tapeshelf/internal/web/pages/labels"
)

func labelScreens(s *site) {
	p := labels.New(s.render, s.live, s.app)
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
