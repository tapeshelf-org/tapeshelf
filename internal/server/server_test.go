package server

import (
	"reflect"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/config"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/schedule"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/settings"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/store/storetest"
)

// The setting of the time gets to the scanner.
func TestScanTime(t *testing.T) {
	for value, want := range map[string]*schedule.Daily{"": {Hour: 3}, "4:30": {Hour: 4, Minute: 30}, "off": nil} {
		cfg, err := config.Load([]string{"TAPESHELF_SCAN_AT=" + value, "TAPESHELF_DATA_DIR=" + t.TempDir()})
		if err != nil {
			t.Fatal(err)
		}
		current, err := settings.Open(t.Context(), cfg, storetest.New(t))
		if err != nil {
			t.Fatal(err)
		}
		if got, err := scanTime(current)(t.Context()); err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%q: %+v, %v, want %+v", value, got, err, want)
		}
	}
}
