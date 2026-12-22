package jobs

import (
	"net/http"

	_ "github.com/tapeshelf-org/tapeshelf/internal/api"
	"github.com/tapeshelf-org/tapeshelf/internal/job"
	_ "github.com/tapeshelf-org/tapeshelf/internal/store"
	_ "github.com/tapeshelf-org/tapeshelf/internal/store/gen"
	_ "github.com/tapeshelf-org/tapeshelf/test/golden"
	_ "github.com/tapeshelf-org/tapeshelf/tools/lint"

	_ "github.com/tapeshelf-org/tapeshelf/internal/app/fixture"
	_ "github.com/tapeshelf-org/tapeshelf/internal/web/demo"
)

func page(http.ResponseWriter, *http.Request) { job.Start(job.Queued) }
