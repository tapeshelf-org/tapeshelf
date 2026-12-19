package layout

import "context"

// Demo says that a page shows sample data. Both shells then have a notice with links to
// the same part of tapeshelf in the other examples.
type Demo struct {
	Scenarios []DemoLink
}

// DemoLink is an example in the switch.
type DemoLink struct {
	Label   string
	URL     string
	Current bool
}

type demoKey struct{}

// WithDemo returns a context for rendering in demo mode. It is in the context because a
// page must not be able to forget it.
func WithDemo(ctx context.Context, d Demo) context.Context {
	return context.WithValue(ctx, demoKey{}, d)
}

func demoOf(ctx context.Context) Demo {
	d, _ := ctx.Value(demoKey{}).(Demo)
	return d
}
