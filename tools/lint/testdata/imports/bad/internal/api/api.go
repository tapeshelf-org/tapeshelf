package api

import (
	queue "github.com/tapeshelf-org/tapeshelf/internal/job"
	_ "github.com/tapeshelf-org/tapeshelf/internal/settings"
	_ "github.com/tapeshelf-org/tapeshelf/internal/web/format"
)

var start = queue.Start
