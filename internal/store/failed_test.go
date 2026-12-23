package store_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"syscall"
	"testing"

	"github.com/tapeshelf-org/tapeshelf/internal/store"
	"github.com/tapeshelf-org/tapeshelf/internal/store/gen"
)

// What the database refuses to store is another thing than a database that cannot store anything.
func TestFailed(t *testing.T) {
	t.Parallel()
	s, err := store.Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	refused := s.WriteTx(t.Context(), func(q *gen.Queries) error {
		return q.SetRecoveryTape(context.Background(), gen.SetRecoveryTapeParams{VolumeUuid: "one", State: "no such state"})
	})
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		err  error
		want bool
	}{
		{refused, false}, {errors.New("not a part of the file"), false}, {nil, false},
		{fmt.Errorf("write: %w", syscall.EIO), true}, {sql.ErrTxDone, true},
	} {
		if got := store.Failed(tt.err); got != tt.want {
			t.Errorf("%v: %t", tt.err, got)
		}
	}
}
