package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"time"
)

// Source says where the value of a setting comes from.
type Source string

const (
	FromEnv     Source = "env"
	FromUI      Source = "ui"
	FromDefault Source = "default"
)

// Setting is a value with its source.
type Setting[T any] struct {
	Value  T      `json:"value"`
	Source Source `json:"source"`
	// EnvVar is the variable that sets the value, or that could set it.
	EnvVar string `json:"env_var"`
}

// Settings is everything that the Settings screens show. docs/api.md describes
// its JSON form. It never contains a secret.
type Settings struct {
	// Version starts at 1 and changes with every change in the user interface, but
	// not with the environment. The settings package sets it.
	Version int64 `json:"version"`

	Access    AccessSettings       `json:"access"`
	Notify    NotificationSettings `json:"notify"`
	Numbering NumberingSettings    `json:"numbering"`
	Catalog   CatalogSettings      `json:"catalog"`
	Checks    CheckSettings        `json:"checks"`
	Scan      ScanSettings         `json:"scan"`
	Drives    DriveSettings        `json:"drives"`
	Writing   WritingSettings      `json:"writing"`
	Web       WebSettings          `json:"web"`
}

// AccessSettings control sign-in through a reverse proxy.
type AccessSettings struct {
	// TrustedProxy is an IP address or a network in CIDR form. Only requests
	// from there may name the user. It is empty when there is no proxy. A network
	// is accepted, as it always was, but TrustsNetwork makes the start and
	// Settings › Access & API warn about it.
	TrustedProxy Setting[string] `json:"trusted_proxy"`
	UserHeader   Setting[string] `json:"user_header"`
	// ProxyOnly refuses requests that neither come from TrustedProxy nor have a
	// token. The default has no meaning while TrustedProxy is empty, and WithUI
	// refuses true from any other source then.
	ProxyOnly Setting[bool] `json:"proxy_only"`
}

// TrustedNetwork is TrustedProxy as a network, in which one address is a network
// too. It is the zero Prefix, which contains nothing, when there is no proxy. An
// IPv4 network in IPv6 form becomes a plain one.
func (a AccessSettings) TrustedNetwork() netip.Prefix {
	if address, err := netip.ParseAddr(a.TrustedProxy.Value); err == nil {
		address = address.Unmap().WithZone("")
		return netip.PrefixFrom(address, address.BitLen())
	}
	network, err := netip.ParsePrefix(a.TrustedProxy.Value)
	if err != nil {
		return netip.Prefix{}
	}
	const mapped = 96 // bits in front of the IPv4 address
	if network.Addr().Is4In6() && network.Bits() >= mapped {
		return netip.PrefixFrom(network.Addr().Unmap(), network.Bits()-mapped)
	}
	return network
}

// TrustsNetwork says whether TrustedProxy has more than one address. docs/product.md
// asks for the address of the proxy alone: Docker passes on some connections to a
// published port from its gateway, which is in the network of the proxy, and whoever
// sends them could then name any user. It is no error, because a stored value that an
// earlier version accepted must not stop the start.
func (a AccessSettings) TrustsNetwork() bool {
	network := a.TrustedNetwork()
	return network.IsValid() && network.Bits() < network.Addr().BitLen()
}

// check refuses settings with which the owner would believe to be protected, or
// would be locked out. The single values are valid.
func (a AccessSettings) check() error {
	network := a.TrustedNetwork()
	if network.IsValid() && network.Bits() == 0 {
		return &InvalidError{"access.trusted_proxy", "must not contain every address, because then everybody could name any user. " +
			"Set " + a.TrustedProxy.EnvVar + " to the address of the reverse proxy."}
	}
	// The default has no meaning without a proxy. A value that somebody has set
	// must not be ignored.
	if !network.IsValid() && a.ProxyOnly.Value && a.ProxyOnly.Source != FromDefault {
		return &InvalidError{"access.proxy_only", "must not be true without a trusted proxy, because then nobody could sign in. " +
			"Set " + a.TrustedProxy.EnvVar + " too, or remove " + a.ProxyOnly.EnvVar + "."}
	}
	return nil
}

// NotificationSettings say where messages go and when. The credentials are in
// Secrets. Only whoever may change the settings sees the addresses whole; see
// Settings.ForReaders.
type NotificationSettings struct {
	NtfyURL Address `json:"ntfy_url"`
	// SMTPURL may name a user but never holds a password.
	SMTPURL Address `json:"smtp_url"`
	MailTo  Address `json:"mail_to"`
	// ExtraURLs shows only the service of each URL, such as "gotify://…",
	// because the rest usually contains a token. Secrets has the full URLs.
	ExtraURLs Setting[[]string] `json:"extra_urls"`
	// QuietFrom and QuietTo are times of day such as "23:00".
	QuietFrom Setting[string] `json:"quiet_from"`
	QuietTo   Setting[string] `json:"quiet_to"`
	// Rules has one entry for each NotifyEvent. It has no variable, so it can
	// always be changed in the user interface.
	Rules         []NotifyRule  `json:"rules"`
	WeeklySummary Setting[bool] `json:"weekly_summary"`
}

// Address is a setting with an address for messages. Its JSON has "set" in
// addition, which says whether there is one, also when the value is masked.
type Address struct{ Setting[string] }

func (a Address) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Setting[string]
		Set bool `json:"set"`
	}{a.Setting, a.Value != ""})
}

// ForReaders returns the settings for somebody who may not change them: the
// addresses for messages only in part, such as "https://ntfy.sh/…". On ntfy.sh the
// topic works as a password, because whoever knows it reads every message and can
// send some. The user of the mail server is half of what signs in there, and the
// mailbox that gets the messages is nobody's business either. What stays says where
// messages go. An empty address stays empty.
func (s Settings) ForReaders() Settings {
	n := &s.Notify
	n.NtfyURL.Value = masked(n.NtfyURL.Value, func(u *url.URL) string { return u.Scheme + "://" + u.Host + "/…" })
	n.SMTPURL.Value = masked(n.SMTPURL.Value, func(u *url.URL) string {
		if u.User == nil {
			return u.String()
		}
		return u.Scheme + "://…@" + u.Host
	})
	// The part before the last @ can have one of its own, in quotes.
	if at := strings.LastIndex(n.MailTo.Value, "@"); at >= 0 {
		n.MailTo.Value = "…" + n.MailTo.Value[at:]
	} else if n.MailTo.Value != "" {
		n.MailTo.Value = "…"
	}
	return s
}

// masked returns what part keeps of an address. The checks let only addresses
// through, but a value that is none is masked whole.
func masked(address string, part func(*url.URL) string) string {
	if address == "" {
		return ""
	}
	u, err := url.Parse(address)
	if err != nil || u.Host == "" {
		return "…"
	}
	return part(u)
}

// NotifyEvent is a kind of notification.
type NotifyEvent string

const (
	EventTapeNeeded     NotifyEvent = "tape_needed"
	EventProblem        NotifyEvent = "problem"
	EventJobFinished    NotifyEvent = "job_finished"
	EventCheckOrCopyDue NotifyEvent = "check_or_copy_due"
	EventExporterFailed NotifyEvent = "exporter_failed"
	EventTapeEjected    NotifyEvent = "tape_ejected"
	EventBufferNeeded   NotifyEvent = "buffer_needed"
	EventWeeklySummary  NotifyEvent = "weekly_summary"
)

// NotifyRule says which channels get an event.
type NotifyRule struct {
	Event NotifyEvent `json:"event"`
	Phone bool        `json:"phone"`
	Email bool        `json:"email"`
	// MinJobSeconds is for EventJobFinished: shorter jobs are not reported.
	MinJobSeconds int `json:"min_job_seconds"`
}

// Occurs reports whether an event can happen with these settings. Nobody has to know about one
// that cannot.
func (s Settings) Occurs(event NotifyEvent) bool {
	return event != EventTapeEjected || s.Drives.EjectAfter() > 0
}

// NumberingSettings control the numbers of new tapes. A tape that has a number
// keeps it, so never compute the number of an existing tape from these.
type NumberingSettings struct {
	Prefix     Setting[string] `json:"prefix"`
	Digits     Setting[int]    `json:"digits"`
	CopyScheme Setting[string] `json:"copy_scheme"`
}

// The values of NumberingSettings.CopyScheme.
const (
	CopyPlus100  = "plus_100"  // copy 2 of T006 is T106
	CopyNextFree = "next_free" // copy 2 gets the next unused number
)

// CatalogSettings control the catalog backups and what the catalog keeps about
// a file.
type CatalogSettings struct {
	BackupDir  Setting[string] `json:"backup_dir"`
	BackupKeep Setting[int]    `json:"backup_keep"`
	KeepOwner  Setting[bool]   `json:"keep_owner"`
	KeepMime   Setting[bool]   `json:"keep_mime"`
	KeepXattrs Setting[bool]   `json:"keep_xattrs"`
}

// CheckSettings control the regular reading of tapes.
type CheckSettings struct {
	EveryMonths Setting[int] `json:"every_months"`
}

// ScanSettings control the regular comparison of the storage folder with the
// catalog.
type ScanSettings struct {
	// At is a time of day such as "03:00", or Off.
	At Setting[string] `json:"at"`
}

// Off is the value of ScanSettings.At for no scan by itself.
const Off = "off"

// DriveSettings control what tapeshelf does with a drive by itself.
type DriveSettings struct {
	// EjectAfterMinutes is how long a tape that no job needs stays in the drive until it is
	// ejected. 0 means that it stays there until somebody ejects it.
	EjectAfterMinutes Setting[int] `json:"eject_after_minutes"`
	// PowerOffAfterMinutes is how long nothing needs a computer with drives until tapeshelf switches
	// it off, or 0 for never. It is for every computer that allows it; see the package switchoff.
	PowerOffAfterMinutes Setting[int] `json:"poweroff_after_minutes"`
}

// EjectAfter returns EjectAfterMinutes as a duration. It is 0 if nothing is ejected.
func (d DriveSettings) EjectAfter() time.Duration {
	return time.Duration(d.EjectAfterMinutes.Value) * time.Minute
}

// PowerOffAfter returns PowerOffAfterMinutes as a duration. It is 0 if no computer is switched off.
func (d DriveSettings) PowerOffAfter() time.Duration {
	return time.Duration(d.PowerOffAfterMinutes.Value) * time.Minute
}

// The limits of DriveSettings.PowerOffAfterMinutes, which can also be 0. The least is enough for
// somebody who has switched the computer on and looks for a tape, and for the jobs that tapeshelf
// adds by itself after another one.
const (
	PowerOffAfterLeast = 10
	PowerOffAfterMost  = 24 * 60
)

// The limits of DriveSettings.EjectAfterMinutes, which can also be 0. Tapeshelf adds the next
// job by itself some seconds after the last one, and a person who has just inserted a tape needs
// some minutes to say what it is for. Whoever wants to wait for more than a day can eject the
// tape.
const (
	EjectAfterLeast = 5
	EjectAfterMost  = 24 * 60

	// EjectAfterUsual is what the page offers to somebody who switches it on.
	EjectAfterUsual = 30
)

// WritingSettings control how data gets from the NAS to a tape.
type WritingSettings struct {
	// BufferMB is how much memory a drive may use for data that waits for the tape,
	// in millions of bytes.
	BufferMB Setting[int] `json:"buffer_mb"`
	// StageBelowMBps is the speed, in millions of bytes per second, below which a
	// source goes through a buffer in the staging folder. 0 means never, and StageBelowSlowest
	// that the tape decides. See StageBelow.
	StageBelowMBps Setting[int] `json:"stage_below_mb_s"`
	// StagingGB is how large the buffer for slow sources in the staging folder may get, in
	// billions of bytes.
	StagingGB Setting[int] `json:"staging_gb"`
	// StageAlways are folders whose files go through the staging folder whatever their speed
	// is, for a source that is fast enough but has gaps.
	StageAlways Setting[[]string] `json:"stage_always"`
	// SyncEveryGB is how much is written, in billions of bytes, until the tape gets an
	// index that has it. An interruption costs at most that much, if the drive keeps its
	// power. See plan.SyncEvery for its limits on a tape.
	SyncEveryGB Setting[int] `json:"sync_every_gb"`
	// SpoolStart says when the tape starts in a drive that has a spool: a folder on a disk next to
	// it in which the files wait for the tape.
	SpoolStart Setting[string] `json:"spool_start"`
}

// The values of WritingSettings.SpoolStart. The tape starts in any case when the spool is full.
const (
	SpoolInTime   = "in_time"  // as soon as the rest will come fast enough, so that the tape does not stop
	SpoolComplete = "complete" // when everything is there
)

// StageBelowSlowest is the value of StageBelowMBps for the lowest speed at which a drive can
// write the tape. That is 47 MB/s with LTO-5 and 177 with LTO-9, so no number is right for all.
const StageBelowSlowest = -1

// StageBelow returns StageBelowMBps in bytes per second. slowest is what it is for
// StageBelowSlowest; see tape.Generation.Slowest.
func (w WritingSettings) StageBelow(slowest int64) int64 {
	if w.StageBelowMBps.Value == StageBelowSlowest {
		return slowest
	}
	return int64(w.StageBelowMBps.Value) * 1e6
}

// WebSettings say how people open tapeshelf.
type WebSettings struct {
	// BaseURL is the address for links that leave tapeshelf, such as a QR code on a
	// label, without a slash at the end: "https://tapes.example.org". If it is
	// empty, access.Address may know one.
	BaseURL Setting[string] `json:"base_url"`
}

// LockedError means that a setting cannot be changed in the user interface,
// because an environment variable sets it.
type LockedError struct {
	Field  string // as in the API, such as "notify.ntfy_url"
	EnvVar string
}

func (e *LockedError) Error() string {
	return fmt.Sprintf("%s is set by %s and cannot be changed here.", e.Field, e.EnvVar)
}

// InvalidError means that a value from the user interface is not acceptable.
type InvalidError struct {
	Field  string
	Reason string // continues a sentence that starts with the field
}

func (e *InvalidError) Error() string {
	return e.Field + " " + e.Reason
}

// CheckUI checks a value in JSON that the user wants to give to a setting, and
// returns the JSON to store. It returns a *LockedError or an *InvalidError, and
// neither contains the value.
func (c *Config) CheckUI(name string, value []byte) (string, error) {
	scratch := *c
	f, err := scratch.changeable(name)
	if err != nil {
		return "", err
	}
	stored, err := f.setUI(value)
	if err != nil {
		return "", &InvalidError{name, err.Error() + "."}
	}
	return stored, nil
}

// CheckReset checks whether the user may return a setting to its default. It
// returns the same errors as CheckUI.
func (c *Config) CheckReset(name string) error {
	_, err := c.changeable(name)
	return err
}

func (c *Config) changeable(name string) (field, error) {
	f, found := find(c.settingsFields(), name)
	switch {
	case !found:
		return field{}, &InvalidError{name, "is not a setting."}
	case f.source() == FromEnv:
		return field{}, &LockedError{name, f.envVar()}
	case f.setUI == nil:
		return field{}, &InvalidError{name, "can contain credentials, so it is never stored. Set " + f.envVar() + " instead."}
	}
	return f, nil
}

// WithUI returns the settings with the values that CheckUI returned earlier.
// The environment wins over them. Names that are not settings are ignored. It
// returns an *InvalidError when values do not go together.
func (c *Config) WithUI(stored map[string]string) (Settings, error) {
	merged := *c
	// The caller may change the result, so it must not share memory with c.
	notify := &merged.settings.Notify
	notify.Rules = slices.Clone(notify.Rules)
	notify.ExtraURLs.Value = slices.Clone(notify.ExtraURLs.Value)

	fields := merged.settingsFields()
	var problems []error
	for _, name := range slices.Sorted(maps.Keys(stored)) {
		f, found := find(fields, name)
		if !found || f.setUI == nil || f.source() == FromEnv {
			continue
		}
		if _, err := f.setUI([]byte(stored[name])); err != nil {
			problem := fmt.Errorf("the stored value of %s is not valid: it %w", name, err)
			if len(f.envVars) > 0 {
				problem = fmt.Errorf("%w; set %s to replace it", problem, f.envVar())
			}
			problems = append(problems, problem)
		}
	}
	if len(problems) > 0 {
		return Settings{}, errors.Join(problems...)
	}
	if err := merged.settings.Access.check(); err != nil {
		return Settings{}, err
	}
	return merged.settings, nil
}

func find(fields []field, name string) (field, bool) {
	i := slices.IndexFunc(fields, func(f field) bool { return f.name == name })
	if i < 0 {
		return field{}, false
	}
	return fields[i], true
}
