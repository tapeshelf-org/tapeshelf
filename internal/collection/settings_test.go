package collection

import "testing"

// A collection from before the setting has one tape for each chain, as it always had.
func TestChainTapesOfStoredSettings(t *testing.T) {
	t.Parallel()
	for stored, want := range map[string]SnapshotSettings{
		"": {EveryMonths: 3, Mode: "incremental", ChainTapes: 1},
		`{"snapshot":{"every_months":6,"mode":"full","pre_command":"make dump"}}`: {EveryMonths: 6, Mode: SnapshotFull, PreCommand: "make dump", ChainTapes: 1},
		`{"snapshot":{"every_months":1,"chain_tapes":3}}`:                         {EveryMonths: 1, Mode: "incremental", ChainTapes: 3},
	} {
		s, err := decode(Snapshot, stored)
		if err != nil || *s.Snapshot != want {
			t.Errorf("%s is read as %+v, %v; want %+v", stored, s.Snapshot, err, want)
		}
		if again, err := decode(Snapshot, s.encode()); err != nil || *again.Snapshot != want {
			t.Errorf("%s is stored and read as %+v, %v; want %+v", stored, again.Snapshot, err, want)
		}
	}
}
