package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// processFields declares the variables that the process needs before it can
// open the catalog. They cannot be changed in the user interface.
func (c *Config) processFields() []field {
	return []field{
		text("", "TAPESHELF_LISTEN", &c.Listen, ":8420", listenAddress),
		text("", "TAPESHELF_HOSTS", &c.Hosts, "", optional(hostNames)),
		text("", "TAPESHELF_DATA_DIR", &c.DataDir, "/data", absolutePath),
		text("", "TAPESHELF_STORAGE_DIR", &c.StorageDir, "/storage", absolutePath),
		text("", "TAPESHELF_STAGING_DIR", &c.StagingDir, "/staging", absolutePath),
		// Provisional until the measurements on the NAS; see the issue tapeshelf-2el.2.
		number("", "TAPESHELF_PREVIEW_WORKERS", &c.PreviewWorkers, 2, 1, 16),
		text("", "TAPESHELF_DRIVE_DEVICE", &c.DriveDevice, "", optional(driveDevice)),
		toggle("", "TAPESHELF_DEV", &c.Dev, false),
		toggle("", "TAPESHELF_DEMO", &c.Demo, false),
		text("", "TAPESHELF_DEMO_TRAFFIC_DIR", &c.DemoTrafficDir, "", optional(absolutePath)),
		text("", "TAPESHELF_DEMO_ADDRESS_HEADER", &c.DemoAddressHeader, "", optional(headerName)),
		secretFile("TAPESHELF_NTFY_TOKEN_FILE", &c.Secrets.NtfyToken),
		secretFile("TAPESHELF_SMTP_PASSWORD_FILE", &c.Secrets.SMTPPassword),
	}
}

// devFields declares the variables of the tools for developers. Load
// processFields first: the default here depends on them.
func (c *Config) devFields() []field {
	return []field{
		text("", "TAPESHELF_DEV_DRIVE_DIR", &c.DevDriveDir, filepath.Join(c.DataDir.Value, "dev-drive"), absolutePath),
		number("", "TAPESHELF_DEV_DRIVE_GENERATION", &c.DevDriveGeneration, 5, 5, 10),
	}
}

// agentFields declares the variables of the command drive-agent. The main program refuses the address.
func (c *Config) agentFields() []field {
	return []field{
		text("", "TAPESHELF_AGENT_SERVER", &c.Agent.Server, "", optional(serverAddress)),
		secretFile("TAPESHELF_AGENT_TOKEN_FILE", &c.Secrets.AgentToken),
		text("", "TAPESHELF_AGENT_SPOOL_DIR", &c.Agent.SpoolDir, "/spool", absolutePath),
		// Only a start: the agent measures its disk, and Settings › Drives advises; see tapeshelf-63w.4.
		number("", "TAPESHELF_AGENT_SPOOL_GB", &c.Agent.SpoolGB, 200, 1, 100000),
		text("", "TAPESHELF_AGENT_POWEROFF_DIR", &c.Agent.PowerOffDir, "", optional(absolutePath)),
	}
}

// settingsFields declares the fields of Settings. A name is the path of the
// field in the JSON form, and also its key in the settings table, so it must
// not change. Load processFields first: a default here depends on them.
func (c *Config) settingsFields() []field {
	s := &c.settings
	return []field{
		text("access.trusted_proxy", "TAPESHELF_TRUSTED_PROXY", &s.Access.TrustedProxy, "", optional(addressOrNetwork)),
		text("access.user_header", "TAPESHELF_USER_HEADER", &s.Access.UserHeader, "Remote-User", headerName),
		toggle("access.proxy_only", "TAPESHELF_PROXY_ONLY", &s.Access.ProxyOnly, true),

		text("notify.ntfy_url", "TAPESHELF_NTFY_URL", &s.Notify.NtfyURL.Setting, "", optional(ntfyURL)),
		text("notify.smtp_url", "TAPESHELF_SMTP_URL", &s.Notify.SMTPURL.Setting, "", optional(smtpURL)),
		text("notify.mail_to", "TAPESHELF_MAIL_TO", &s.Notify.MailTo.Setting, "", optional(mailAddress)),
		secretURLs("notify.extra_urls", "TAPESHELF_NOTIFY_URLS", &s.Notify.ExtraURLs, &c.Secrets.NotifyURLs),
		text("notify.quiet_from", "TAPESHELF_QUIET_FROM", &s.Notify.QuietFrom, "23:00", timeOfDay),
		text("notify.quiet_to", "TAPESHELF_QUIET_TO", &s.Notify.QuietTo, "07:00", timeOfDay),
		rules("notify.rules", &s.Notify.Rules, defaultRules),
		toggle("notify.weekly_summary", "TAPESHELF_WEEKLY_SUMMARY", &s.Notify.WeeklySummary, true),

		// A barcode has six characters for the prefix and the number, so the two
		// limits together must not exceed six. "original + 100" needs three digits.
		text("numbering.prefix", "TAPESHELF_TAPE_PREFIX", &s.Numbering.Prefix, "T", capitalLetters(1, 2)),
		number("numbering.digits", "TAPESHELF_TAPE_DIGITS", &s.Numbering.Digits, 3, 3, 4),
		text("numbering.copy_scheme", "TAPESHELF_COPY_SCHEME", &s.Numbering.CopyScheme, CopyPlus100, oneOf(CopyPlus100, CopyNextFree)),

		text("catalog.backup_dir", "TAPESHELF_BACKUP_DIR", &s.Catalog.BackupDir, filepath.Join(c.StorageDir.Value, "backup", "tapeshelf"), absolutePath),
		number("catalog.backup_keep", "TAPESHELF_BACKUP_KEEP", &s.Catalog.BackupKeep, 30, 1, 365),
		toggle("catalog.keep_owner", "TAPESHELF_KEEP_OWNER", &s.Catalog.KeepOwner, true),
		toggle("catalog.keep_mime", "TAPESHELF_KEEP_MIME", &s.Catalog.KeepMime, true),
		toggle("catalog.keep_xattrs", "TAPESHELF_KEEP_XATTRS", &s.Catalog.KeepXattrs, false),

		number("checks.every_months", "TAPESHELF_CHECK_EVERY_MONTHS", &s.Checks.EveryMonths, 12, 1, 120),

		// An hour before the backup of the catalog, which then has the changes.
		text("scan.at", "TAPESHELF_SCAN_AT", &s.Scan.At, "03:00", timeOfDayOrOff),

		numberOrOff("drives.eject_after_minutes", "TAPESHELF_EJECT_AFTER_MINUTES", &s.Drives.EjectAfterMinutes, 0, EjectAfterLeast, EjectAfterMost),
		numberOrOff("drives.poweroff_after_minutes", "TAPESHELF_POWEROFF_AFTER_MINUTES", &s.Drives.PowerOffAfterMinutes, 0, PowerOffAfterLeast, PowerOffAfterMost),

		// The first default is provisional until the hardware runs; see the issue
		// tapeshelf-ebk.9.
		number("writing.buffer_mb", "TAPESHELF_BUFFER_MB", &s.Writing.BufferMB, 2000, 64, 64000),
		number("writing.stage_below_mb_s", "TAPESHELF_STAGE_BELOW_MB_S", &s.Writing.StageBelowMBps, StageBelowSlowest, StageBelowSlowest, 1000),
		number("writing.staging_gb", "TAPESHELF_STAGING_GB", &s.Writing.StagingGB, 100, 1, 20000),
		folders("writing.stage_always", "TAPESHELF_STAGE_ALWAYS", &s.Writing.StageAlways),
		number("writing.sync_every_gb", "TAPESHELF_SYNC_EVERY_GB", &s.Writing.SyncEveryGB, 10, 1, 1000),
		text("writing.spool_start", "TAPESHELF_SPOOL_START", &s.Writing.SpoolStart, SpoolInTime, oneOf(SpoolInTime, SpoolComplete)),

		text("web.base_url", "TAPESHELF_BASE_URL", &s.Web.BaseURL, "", optional(baseURL)),
	}
}

// defaultRules are the choices on the notifications mockup. It has no exporters; a tape is
// written without them too, so nobody has to run to the phone.
var defaultRules = []NotifyRule{
	{Event: EventTapeNeeded, Phone: true},
	{Event: EventProblem, Phone: true, Email: true},
	{Event: EventJobFinished, Phone: true, MinJobSeconds: 600},
	{Event: EventCheckOrCopyDue, Email: true},
	{Event: EventExporterFailed, Email: true},
	{Event: EventTapeEjected, Phone: true},
	{Event: EventBufferNeeded, Phone: true},
	{Event: EventWeeklySummary, Email: true},
}

// field connects a declaration to the place in a Config where its value goes.
type field struct {
	name    string   // empty when the field is not part of Settings
	envVars []string // empty when no variable sets it
	// load sets the value from env, or else the default.
	load func(env map[string]string) error
	// setUI sets a value from JSON and returns the JSON to store. It is nil when
	// the user interface must not set the field. Its error, like the errors of
	// all checks, continues a sentence and never quotes the value.
	setUI  func(value []byte) (string, error)
	source func() Source
	envVar func() string
}

func text(name, envVar string, target *Setting[string], def string, check func(string) (string, error)) field {
	asIs := func(s string) (string, error) { return s, nil }
	trimmed := func(s string) (string, error) { return check(strings.TrimSpace(s)) }
	return define(name, envVar, target, def, errors.New("must be text"), asIs, trimmed)
}

func toggle(name, envVar string, target *Setting[bool], def bool) field {
	either := func(b bool) (bool, error) { return b, nil }
	return define(name, envVar, target, def, errors.New("must be true or false"), strconv.ParseBool, either)
}

func number(name, envVar string, target *Setting[int], def, low, high int) field {
	wrong := fmt.Errorf("must be a whole number from %d to %d", low, high)
	return numberThat(name, envVar, target, def, wrong, func(n int) bool { return n >= low && n <= high })
}

// numberOrOff is number for something that 0 switches off.
func numberOrOff(name, envVar string, target *Setting[int], def, low, high int) field {
	wrong := fmt.Errorf("must be 0 or a whole number from %d to %d", low, high)
	return numberThat(name, envVar, target, def, wrong, func(n int) bool { return n == 0 || n >= low && n <= high })
}

func numberThat(name, envVar string, target *Setting[int], def int, wrong error, ok func(int) bool) field {
	check := func(n int) (int, error) {
		if !ok(n) {
			return 0, wrong
		}
		return n, nil
	}
	return define(name, envVar, target, def, wrong, strconv.Atoi, check)
}

// folders declares a list of folders, which is empty by default. A variable separates them
// with commas. Each is there once, and in order.
func folders(name, envVar string, target *Setting[[]string]) field {
	wrong := errors.New("must be a list of absolute paths, such as /storage/movies")
	split := func(s string) ([]string, error) { return strings.Split(s, ","), nil }
	clean := func(list []string) ([]string, error) {
		paths := []string{} // not nil, so that the JSON form is a list and not null
		for _, p := range list {
			p, err := absolutePath(strings.TrimSpace(p))
			if err != nil {
				return nil, wrong
			}
			paths = append(paths, p)
		}
		slices.Sort(paths)
		return slices.Compact(paths), nil
	}
	return define(name, envVar, target, []string{}, wrong, split, clean)
}

// define declares a setting with one variable. wrongType is the error for a
// value that is not a T. check returns the value in its normal form.
func define[T any](name, envVar string, target *Setting[T], def T, wrongType error,
	fromText func(string) (T, error), check func(T) (T, error)) field {
	return field{
		name:    name,
		envVars: []string{envVar},
		load: func(env map[string]string) error {
			*target = Setting[T]{def, FromDefault, envVar}
			if env[envVar] == "" {
				return nil
			}
			value, err := fromText(env[envVar])
			if err != nil {
				return fmt.Errorf("%s %w", envVar, wrongType)
			}
			if value, err = check(value); err != nil {
				return fmt.Errorf("%s %w", envVar, err)
			}
			*target = Setting[T]{value, FromEnv, envVar}
			return nil
		},
		setUI: func(raw []byte) (string, error) {
			// Through a pointer, because null would leave a T unchanged.
			var value *T
			if json.Unmarshal(raw, &value) != nil || value == nil {
				return "", wrongType
			}
			checked, err := check(*value)
			if err != nil {
				return "", err
			}
			*target = Setting[T]{checked, FromUI, envVar}
			stored, err := json.Marshal(checked)
			return string(stored), err
		},
		source: func() Source { return target.Source },
		envVar: func() string { return target.EnvVar },
	}
}

// secretFile declares a variable that names a file with a secret.
func secretFile(envVar string, target *Secret) field {
	return field{
		envVars: []string{envVar},
		load: func(env map[string]string) error {
			if env[envVar] == "" {
				return nil
			}
			content, err := readSecretFile(env[envVar])
			if err == nil {
				content, err = singleLine(content)
			}
			if err != nil {
				return fmt.Errorf("%s %w", envVar, err)
			}
			*target = NewSecret(content)
			return nil
		},
	}
}

// secretURLs declares a list of shoutrrr URLs, given in envVar or in a file that
// envVar + "_FILE" names. Most of them contain a token and nothing tells which
// ones do not. So the full URLs are secrets, target gets only the services, and
// the user interface cannot set them.
func secretURLs(name, envVar string, target *Setting[[]string], secrets *[]Secret) field {
	fileVar := envVar + "_FILE"
	return field{
		name:    name,
		envVars: []string{envVar, fileVar},
		load: func(env map[string]string) error {
			// Not nil, so that the JSON form is a list and not null.
			*target = Setting[[]string]{[]string{}, FromDefault, envVar}
			used, list := envVar, env[envVar]
			if env[fileVar] != "" {
				if list != "" {
					return fmt.Errorf("%s and %s are both set; remove one", envVar, fileVar)
				}
				used = fileVar
				var err error
				if list, err = readSecretFile(env[fileVar]); err != nil {
					return fmt.Errorf("%s %w", fileVar, err)
				}
			}
			if list == "" {
				return nil
			}
			urls, services, err := serviceURLs(list)
			if err != nil {
				return fmt.Errorf("%s %w", used, err)
			}
			for _, u := range urls {
				*secrets = append(*secrets, NewSecret(u))
			}
			*target = Setting[[]string]{services, FromEnv, used}
			return nil
		},
		source: func() Source { return target.Source },
		envVar: func() string { return target.EnvVar },
	}
}

// rules declares the notification rules. They have no variable.
func rules(name string, target *[]NotifyRule, def []NotifyRule) field {
	return field{
		name: name,
		load: func(map[string]string) error {
			*target = slices.Clone(def)
			return nil
		},
		setUI: func(raw []byte) (string, error) {
			checked, err := notifyRules(raw, def)
			if err != nil {
				return "", err
			}
			*target = checked
			stored, err := json.Marshal(checked)
			return string(stored), err
		},
		// Never from the environment, and the API reports no source for it.
		source: func() Source { return FromUI },
		envVar: func() string { return "" },
	}
}
