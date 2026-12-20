package store

import "context"

// Sync makes sure that a power cut takes nothing of what was committed so far. A commit to
// this database does not do that by itself. done is false if somebody else was reading for
// so long that it did not work; then nothing is wrong, and somebody tries again later.
func (p *Previews) Sync(ctx context.Context) (done bool, err error) {
	var busy, written, moved int64
	err = p.writer.QueryRowContext(ctx, "PRAGMA wal_checkpoint(FULL)").Scan(&busy, &written, &moved)
	return busy == 0, err
}
