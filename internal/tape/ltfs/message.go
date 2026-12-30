package ltfs

import (
	"context"
	"log/slog"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Message is one line that an LTFS program printed.
type Message struct {
	// ID is the number of the message with its severity, such as "11095E". The
	// wording can change between releases, and the number does not. It is empty
	// for a line that does not come from LTFS itself, such as one from libfuse.
	ID   string
	Text string
}

// messageLine matches "LTFS11095E text". The ltfs program puts the number of the
// thread before it. See MSG_PREFIX and MSG_PREFIX_TID in libltfs/ltfslogging.c.
var messageLine = regexp.MustCompile(`^(?:[0-9a-f]+ )?LTFS(\d{4,5}[EWID]) (.*)$`)

func parseMessage(line string) Message {
	line = strings.ToValidUTF8(line, string(utf8.RuneError))
	if m := messageLine.FindStringSubmatch(line); m != nil {
		return Message{ID: m[1], Text: m[2]}
	}
	return Message{Text: line}
}

func (m Message) String() string {
	if m.ID == "" {
		return m.Text
	}
	return "LTFS" + m.ID + " " + m.Text
}

// isError reports whether LTFS marked the message as an error.
func (m Message) isError() bool { return strings.HasSuffix(m.ID, "E") }

// errorCode matches the codes in messages, such as "(-20301)". They are the
// constants in libltfs/ltfs_error.h and libltfs/tape_ops.h.
var errorCode = regexp.MustCompile(`\(-(\d+)\)`)

// code returns the last error code in the message, or 0.
func (m Message) code() int {
	all := errorCode.FindAllStringSubmatch(m.Text, -1)
	if all == nil {
		return 0
	}
	code, err := strconv.Atoi(all[len(all)-1][1])
	if err != nil {
		return 0
	}
	return code
}

// noTimeouts is the ID of "The timeout table is not configured: SCSI OP code 0x4d. Use the default
// timeout." LTFS prints it before each command for which its table of the drive has no time, so several
// times a minute, and then waits a minute for the answer (get_timeout in vendor_compat.c). Nothing is
// wrong with the drive or the tape.
const noTimeouts = "39805W"

func (m Message) log(log *slog.Logger, program string) {
	if m.Text == "" {
		return
	}
	level := slog.LevelInfo
	switch {
	case m.isError():
		level = slog.LevelError
	case m.ID == noTimeouts:
		level = slog.LevelDebug
	case m.ID == "" || strings.HasSuffix(m.ID, "W"):
		level = slog.LevelWarn
	case strings.HasSuffix(m.ID, "D"):
		level = slog.LevelDebug
	}
	log.Log(context.Background(), level, m.Text, "program", program, "ltfs_message", m.ID)
}

func has(messages []Message, ids ...string) bool {
	for _, m := range messages {
		for _, id := range ids {
			if m.ID == id {
				return true
			}
		}
	}
	return false
}

// printable reports whether s is valid UTF-8 without control characters. A line
// break in a name could forge a message of LTFS.
func printable(s string) bool {
	return utf8.ValidString(s) && !strings.ContainsFunc(s, unicode.IsControl)
}
