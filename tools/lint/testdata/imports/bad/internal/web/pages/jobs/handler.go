package jobs

import (
	"net/http"

	_ "github.com/mikolajmikolajczyk/tapeshelf/internal/api"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	_ "github.com/mikolajmikolajczyk/tapeshelf/internal/store"
	_ "github.com/mikolajmikolajczyk/tapeshelf/internal/store/gen"
	_ "github.com/mikolajmikolajczyk/tapeshelf/test/golden"
	_ "github.com/mikolajmikolajczyk/tapeshelf/tools/lint"

	_ "github.com/mikolajmikolajczyk/tapeshelf/internal/app/fixture"
	_ "github.com/mikolajmikolajczyk/tapeshelf/internal/web/demo"
)

func page(http.ResponseWriter, *http.Request) { job.Start(job.Queued) }
