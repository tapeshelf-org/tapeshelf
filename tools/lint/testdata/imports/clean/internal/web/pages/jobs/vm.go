package jobs

import "github.com/mikolajmikolajczyk/tapeshelf/internal/job"

// app returns structs of the domains, so types, constants and conversions are fine.
func waits(j job.Job) bool { return j.State == job.Queued || j.State == job.State("paused") }
