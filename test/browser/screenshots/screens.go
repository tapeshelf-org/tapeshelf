package screenshots

import "github.com/mikolajmikolajczyk/tapeshelf/internal/web/routes"

// Screens are the ones that `make screenshots` renders. Add a line when you port
// a mockup. Mockup is the name of its file in design/screenshots, without .png.
var Screens = []Screen{
	{URL: routes.DevUI()},
	{URL: routes.Overview(), Mockup: "08-Home"},
	{URL: routes.Jobs(), Mockup: "13-JobsSimple"},
	{URL: routes.Setup(), Mockup: "01-SetupDrive"},
}
