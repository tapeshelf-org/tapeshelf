// Package fetch loads what a page shows.
package fetch

import "context"

// Get loads one thing. After an error it does nothing, so several can follow each other, and
// the error is checked once behind the last one.
func Get[T any](ctx context.Context, err *error, load func(context.Context) (T, error)) (result T) {
	if *err == nil {
		result, *err = load(ctx)
	}
	return result
}
