package web

import "github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"

var overviewBuilders = map[string]builder{
	"Overview":     {"GET", routes.Overview(), "GET /{$}"},
	"DriveAdopt":   {"POST", routes.DriveAdopt("a b/c"), "POST /drives/{id}/adopt"},
	"DriveDismiss": {"POST", routes.DriveDismiss("a b/c"), "POST /drives/{id}/dismiss"},
}
