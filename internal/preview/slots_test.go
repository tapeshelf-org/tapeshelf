package preview_test

import (
	"context"
	"errors"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/config"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/preview"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/preview/previewtest"
)

// Photos, videos and the pictures of entries take the same slots, and give them back whatever
// happens.
func TestSlots(t *testing.T) {
	t.Parallel()
	photo := previewtest.Photo{Width: 40, Height: 30}.JPEG()
	script := previewtest.Script(t, "exit 1")
	slots := make(preview.Slots, 2)
	tools := preview.Tools{VipsThumbnail: script, FFmpeg: script, Slots: slots}
	m, films := maker(t, tools), maker(t, preview.Tools{ExifTool: script, FFmpeg: script, Slots: slots})
	programs := map[string]func(context.Context) (string, error){
		"an entry": func(ctx context.Context) (string, error) {
			_, failure, err := tools.EntryPicture(ctx, file(t, "a", photo).Open)
			return failure, err
		},
		"a photo": func(ctx context.Context) (string, error) {
			r, err := m.Make(ctx, file(t, "a.jpg", photo), preview.Want{Px: 400})
			return r.Failure, err
		},
		"a frame": func(ctx context.Context) (string, error) {
			r, err := films.Make(ctx, file(t, "a.mp4", photo), preview.Want{Px: 400})
			return r.Failure, err
		},
	}
	slots <- struct{}{}
	for name, start := range programs {
		failure, err := start(t.Context())
		if err != nil || !strings.Contains(failure, "could not read it") || len(slots) != 1 {
			t.Errorf("%s with a slot: %q, %v, and %d slots are taken", name, failure, err, len(slots))
		}
	}
	slots <- struct{}{}
	for name, start := range programs {
		// The end of the wait is nobody's fault.
		ctx, stop := context.WithTimeout(t.Context(), 50*time.Millisecond)
		if failure, err := start(ctx); failure != "" || !errors.Is(err, context.DeadlineExceeded) || len(slots) != 2 {
			t.Errorf("%s without a slot: %q, %v, and %d slots are taken", name, failure, err, len(slots))
		}
		stop()
	}
}

func TestAtOnce(t *testing.T) {
	t.Parallel()
	if n := preview.AtOnce(config.Setting[int]{Value: 1, Source: config.FromEnv}); n != 1 {
		t.Errorf("the user has allowed one, and there are %d", n)
	}
	if n, want := preview.AtOnce(config.Setting[int]{Value: 2, Source: config.FromDefault}), max(2, min(runtime.GOMAXPROCS(0), 8)); n != want {
		t.Errorf("with %d processors, there are %d, want %d", runtime.GOMAXPROCS(0), n, want)
	}
}
