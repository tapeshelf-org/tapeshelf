package app

import (
	"slices"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/config"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/notify"
)

// A channel says what it tells, and how long a job has to take before its end is told.
func TestMessagesOf(t *testing.T) {
	t.Parallel()
	cfg, err := config.Load([]string{"TAPESHELF_DATA_DIR=" + t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	s, err := cfg.WithUI(nil)
	if err != nil {
		t.Fatal(err)
	}
	all := MessagesOf(s, func(c notify.Channel) bool { return c == notify.Ntfy })
	if len(all) != 1 || all[0].Channel != notify.Ntfy || !slices.Contains(all[0].Events, config.EventJobFinished) || all[0].Longer.Seconds() != 600 {
		t.Errorf("with the defaults: %+v", all)
	}
	if all := MessagesOf(s, func(notify.Channel) bool { return false }); len(all) != 0 {
		t.Errorf("without a channel: %+v", all)
	}
}
