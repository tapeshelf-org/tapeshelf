// Package filemeta has what tapeshelf can keep about a file besides its path, size, time
// and content: the owner with the permissions, the type, and the extended attributes. The
// user switches each of them on or off, see Keep. The details of photos are something
// else; the package preview has them.
//
// # Extended attributes
//
// Only those with a name that begins with "user." are read and restored, because only
// they were put there by somebody or by a program of the user. "security.*", "trusted.*"
// and "system.*" belong to the system on which the file is, and a tape that brings them to
// another one could give a program more rights than it should have. An access control list
// is one of them, so it is not kept either.
//
// Two names are left out although they begin with "user.": Samba and Netatalk write them
// to every file by themselves. They have times in them, so every file would have a set of
// its own, and they mean nothing to another server.
//
// A file can have MaxAttributes of them with MaxSize bytes, names and values together.
// That is about what ext4 has room for. They are taken in the order of their names; one
// that does not fit any more is left out as a whole, and those behind it are still tried.
// How many are missing is counted, so that nobody takes a part for everything.
//
// The values are bytes, and may be secret. They are in the catalog and on the tapes only
// as long as the user wants it, and the API shows their names and sizes only.
package filemeta

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/config"
)

// Keep says what is kept about files.
type Keep struct{ Owner, Type, Attributes bool }

// KeepOf returns what the user has chosen.
func KeepOf(s config.CatalogSettings) Keep {
	return Keep{Owner: s.KeepOwner.Value, Type: s.KeepMime.Value, Attributes: s.KeepXattrs.Value}
}

// Owner says whose a file is and who may use it. There are only numbers, because the
// container does not know the users of the NAS: its own list could give a wrong name.
type Owner struct {
	UID, GID uint32
	// Mode has the twelve bits of chmod, so setuid and setgid too. They are shown, but
	// never restored.
	Mode uint16
}

// modeBits are the bits of chmod, and permissions those without setuid, setgid and sticky.
const (
	modeBits    = 0o7777
	permissions = 0o777
)

// OwnerOf takes the owner from what the system says about a file.
func OwnerOf(info *unix.Stat_t) Owner {
	return Owner{UID: info.Uid, GID: info.Gid, Mode: uint16(info.Mode & modeBits)}
}

// Permissions returns the mode without what a restored file never gets.
func (o Owner) Permissions() uint32 { return uint32(o.Mode) & permissions }

// Numbers returns the owner and the group as chown takes them, such as "1000:100".
func (o Owner) Numbers() string { return fmt.Sprintf("%d:%d", o.UID, o.GID) }

// Octal returns the mode as chmod takes it, such as "0644".
func (o Owner) Octal() string { return fmt.Sprintf("%04o", o.Mode) }

// ParseOwner undoes Numbers and Octal.
func ParseOwner(numbers, octal string) (*Owner, error) {
	user, group, ok := strings.Cut(numbers, ":")
	uid, err1 := strconv.ParseUint(user, 10, 32)
	gid, err2 := strconv.ParseUint(group, 10, 32)
	mode, err3 := strconv.ParseUint(octal, 8, 16)
	if err := errors.Join(err1, err2, err3); err != nil || !ok || mode > modeBits {
		return nil, errors.New("the owner is not UID:GID with an octal mode")
	}
	return &Owner{UID: uint32(uid), GID: uint32(gid), Mode: uint16(mode)}, nil
}
