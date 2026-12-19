package jobs

import (
	"github.com/mikolajmikolajczyk/tapeshelf/internal/app"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/format"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/web/layout"
)

type PageVM struct {
	Shell layout.ShellVM
	Size  string
	Pct   int
}

func toPageVM(job app.Job) PageVM { return PageVM{Size: format.Bytes(job.Size), Pct: job.Pct} }
