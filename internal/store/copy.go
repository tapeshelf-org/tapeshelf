package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

var (
	// ErrDamaged means that SQLite cannot read the whole database.
	ErrDamaged = errors.New("the database is damaged")
	// ErrNoRoom means that the disk is full.
	ErrNoRoom = errors.New("the disk is full")
)

// notInCopies has the tables that are empty in a copy of the catalog. A copy can
// lie on a share that others read, or on a tape that leaves the house, and it is
// what the catalog is recovered from. TestCopyDecidesAboutEveryTable has the
// reason for every other table to be in it.
var notInCopies = []string{
	// Answers to requests, for 24 hours. Nobody will ask for them again.
	"idempotency_keys",
	// The hashes of the tokens. With them, a recovery would bring a token back that
	// was revoked after the copy was made.
	"tokens",
	// The names of tokens are nobody's business either. What it costs is in docs/drive-agent.md, "A computer that
	// knocks": after the loss of the catalog, nobody knows any more which tokens were revoked.
	"revoked_tokens",
	// What the user was told. A recovered instance tells once more what is still so. The
	// rest is old news, and tapes are kept by other people too.
	"notices", "notice_sends", "notices_since", "channel_messages",
	// Which tape is in a drive, and which one has just come out. A copy is read much later.
	"ejections", "drive_tapes",
	// Whether this very instance was recovered, and from which tapes.
	"recovery_state",
	// What is on its way to a tape at this moment. A recovered job finds the tape in another state,
	// and writes what it does not know there once more.
	"announced_files",
}

// notOnTapes has what is removed in addition from a copy for a tape, because other people
// keep tapes at other places. A backup on the NAS has it. TestCopyForTape looks for it.
// OpenCopy removes it too: a tape can be from before a rule, or somebody has changed it.
var notOnTapes = []string{
	// Whoever knows the topic of ntfy reads every message and can send some. The address
	// for mail is nobody's business either.
	"DELETE FROM settings WHERE key GLOB 'notify.*'",
	// The address of the proxy and the header with the user say how to get in here. A recovery takes none of
	// them from a tape: the sign-in is that of the new instance.
	"DELETE FROM settings WHERE key GLOB 'access.*'",
	// A command can have a password in it. And a recovery must not run a command because a
	// tape says so.
	"UPDATE collections SET settings = json_remove(settings, '$.snapshot.pre_command') WHERE json_type(settings, '$.snapshot.pre_command') IS NOT NULL",
	// encoding/json also finds the command under Pre_Command, and the last one of two. tapeshelf writes
	// neither, so nothing is lost with the other settings.
	"UPDATE collections SET settings = '{}' WHERE EXISTS (SELECT 1 FROM json_tree(collections.settings) WHERE lower(key) = 'pre_command')",
	// The log of these jobs has what the command has written, and that can be a secret too.
	"DELETE FROM job_log WHERE job IN (SELECT id FROM jobs WHERE kind = 'snapshot')",
	// The job that describes a tape has read its snapshot back already. Whoever recovers the
	// catalog from that tape has the snapshot, whatever comes of the job.
	"UPDATE snapshots SET job_id = NULL WHERE volume_id IS NOT NULL",
	"DELETE FROM snapshots WHERE volume_id IS NULL",
	"UPDATE snapshot_copies SET job_id = NULL",
	// Where photos were taken says where somebody lives, also on a tape with games. The
	// photos themselves still say it, and after a recovery it is read from them again.
	"UPDATE photo_details SET latitude = NULL, longitude = NULL, with_gps = 0 WHERE with_gps = 1",
}

// CopyForTape is CopyTo without what must not leave the house; see notOnTapes.
func (s *Store) CopyForTape(ctx context.Context, path string) error {
	return s.copyTo(ctx, path, notOnTapes)
}

// CopyTo writes a copy of the database to a new file at path, which only the owner
// can read. The copy has everything that was committed when the call began, except
// for what is in the tables of notInCopies. Writers go on meanwhile. The log grows
// with what they write until the copy is done.
//
// The copy needs as much room as the database. It is not synced to the disk. It is
// complete in this one file, and store.Open accepts it under the name FileName. If
// CopyTo fails, it leaves no file behind, and the error can be ErrDamaged or
// ErrNoRoom.
func (s *Store) CopyTo(ctx context.Context, path string) error { return s.copyTo(ctx, path, nil) }

func (s *Store) copyTo(ctx context.Context, path string, also []string) (err error) {
	path, err = filepath.Abs(path)
	if err != nil {
		return err
	}
	// SQLite would create it for everybody to read. It accepts an empty file.
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			for _, name := range []string{path, path + "-journal"} {
				if removeErr := os.Remove(name); !errors.Is(removeErr, fs.ErrNotExist) {
					err = errors.Join(err, removeErr)
				}
			}
		}
	}()
	if err := f.Close(); err != nil {
		return err
	}
	if err := s.vacuumInto(ctx, path); err != nil {
		return fmt.Errorf("copy the catalog: %w", reasonOf(err))
	}
	if err := strip(ctx, path, also); err != nil {
		return fmt.Errorf("remove what does not belong into a copy of the catalog: %w", reasonOf(err))
	}
	return nil
}

// reasonOf adds ErrDamaged or ErrNoRoom to an error of SQLite that means it.
func reasonOf(err error) error {
	if failed, ok := errors.AsType[*sqlite.Error](err); ok {
		switch failed.Code() & 0xff { // the rest is a detail
		case sqlite3.SQLITE_CORRUPT, sqlite3.SQLITE_NOTADB:
			return fmt.Errorf("%w: %w", ErrDamaged, err)
		case sqlite3.SQLITE_FULL:
			return fmt.Errorf("%w: %w", ErrNoRoom, err)
		}
	}
	return err
}

// vacuumInto has a connection of its own, because SQLite takes the command for a
// write, which the readers refuse. It reads one state of the database and takes no
// lock that a writer needs.
func (s *Store) vacuumInto(ctx context.Context, path string) (err error) {
	db, err := openPool(s.path, 1, nil)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	_, err = db.ExecContext(ctx, "VACUUM INTO ?", path)
	return err
}

// strip empties the tables of notInCopies in the copy at path, and then carries out the
// statements.
func strip(ctx context.Context, path string, also []string) (err error) {
	dsn := url.URL{Scheme: "file", Path: path, RawQuery: url.Values{
		"mode": {"rw"},
		// A copy that was not finished is thrown away, so nothing has to be safe.
		"_journal_mode": {"MEMORY"}, "_synchronous": {"OFF"}, "_locking_mode": {"EXCLUSIVE"},
		// Otherwise the deleted rows would still be in the file.
		"_pragma": {"secure_delete(1)"},
	}.Encode()}
	db, err := sql.Open("sqlite", dsn.String())
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	db.SetMaxOpenConns(1)
	return inTx(ctx, db, "BEGIN", func(c *sql.Conn) error { return remove(ctx, c, also) })
}

// remove empties the tables of notInCopies and carries out the statements, in the transaction of c.
func remove(ctx context.Context, c *sql.Conn, also []string) error {
	for _, table := range notInCopies {
		if _, err := c.ExecContext(ctx, "DELETE FROM "+table); err != nil {
			return err
		}
	}
	for _, statement := range also {
		if _, err := c.ExecContext(ctx, statement); err != nil {
			return err
		}
	}
	return nil
}

// Size returns how many bytes the database takes, without its log.
func (s *Store) Size(ctx context.Context) (size int64, err error) {
	err = s.readers.QueryRowContext(ctx, "SELECT page_count * page_size FROM pragma_page_count, pragma_page_size").Scan(&size)
	return size, err
}
