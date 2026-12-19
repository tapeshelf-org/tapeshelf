package api

import (
	queue "github.com/mikolajmikolajczyk/tapeshelf/internal/job"
	_ "github.com/mikolajmikolajczyk/tapeshelf/internal/settings"
	_ "github.com/mikolajmikolajczyk/tapeshelf/internal/web/format"
)

var start = queue.Start
