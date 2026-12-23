package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/mail"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// A check returns a value in its normal form. Its error continues a sentence
// that starts with the name of the field or variable, and never quotes the
// value or the error of a parser, because those can contain a secret.

// optional accepts an empty value, which means "not configured".
func optional(check func(string) (string, error)) func(string) (string, error) {
	return func(s string) (string, error) {
		if s == "" {
			return "", nil
		}
		return check(s)
	}
}

func listenAddress(s string) (string, error) {
	_, port, err := net.SplitHostPort(s)
	if err == nil {
		_, err = strconv.ParseUint(port, 10, 16)
	}
	if err != nil {
		return "", errors.New("must be an address such as :8420 or 127.0.0.1:8420")
	}
	return s, nil
}

var hostName = regexp.MustCompile(`^[a-z0-9_-]+(\.[a-z0-9_-]+)*$`)

// hostNames accepts names separated by commas, without a scheme or a port.
func hostNames(s string) (string, error) {
	names := strings.Split(strings.ToLower(s), ",")
	for i, name := range names {
		names[i] = strings.TrimSpace(name)
		if !hostName.MatchString(names[i]) {
			return "", errors.New("must be host names separated by commas, such as nas.example.org, without http:// and without a port")
		}
	}
	return strings.Join(names, ","), nil
}

// baseURL accepts the address of a web server without a path, because tapeshelf
// uses paths that begin at the root. It removes a slash at the end.
func baseURL(s string) (string, error) {
	u, err := url.Parse(strings.TrimSuffix(strings.ToLower(s), "/"))
	if err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.User == nil && u.Path == "" && !hasExtras(s) {
		_, notAnAddress := netip.ParseAddr(u.Hostname())
		if notAnAddress == nil || hostName.MatchString(u.Hostname()) {
			return u.String(), nil
		}
	}
	return "", errors.New("must be the address under which you open tapeshelf, such as https://tapes.example.org, without a path")
}

// serverAddress is where the agent finds tapeshelf. Unlike baseURL it may have a path, for a reverse
// proxy that serves tapeshelf below one.
func serverAddress(s string) (string, error) {
	u, err := url.Parse(strings.TrimSuffix(s, "/"))
	if err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Hostname() != "" && u.User == nil && !hasExtras(s) {
		return u.String(), nil
	}
	return "", errors.New("must be the address of tapeshelf, such as https://tapes.example.org, without a user or parameters")
}

func absolutePath(s string) (string, error) {
	if !filepath.IsAbs(s) || strings.ContainsRune(s, 0) {
		return "", errors.New("must be an absolute path")
	}
	return filepath.Clean(s), nil
}

// AnyDrive is the value of Config.DriveDevice for every tape drive of the computer.
const AnyDrive = "auto"

func driveDevice(s string) (string, error) {
	if s == AnyDrive {
		return s, nil
	}
	if path, err := absolutePath(s); err == nil {
		return path, nil
	}
	return "", errors.New("must be auto or the path of a device, such as /dev/sg1")
}

// addressOrNetwork accepts a network, as it always did; AccessSettings.TrustsNetwork warns
// about one.
func addressOrNetwork(s string) (string, error) {
	if _, err := netip.ParseAddr(s); err == nil {
		return s, nil
	}
	if _, err := netip.ParsePrefix(s); err == nil {
		return s, nil
	}
	return "", errors.New("must be the IP address of the reverse proxy, such as 172.20.0.5")
}

var httpToken = regexp.MustCompile("^[A-Za-z0-9!#$%&'*+.^_`|~-]+$")

func headerName(s string) (string, error) {
	if !httpToken.MatchString(s) {
		return "", errors.New("must be the name of an HTTP header, such as Remote-User")
	}
	return s, nil
}

// ntfyURL accepts no place where ntfy takes credentials: the user part and the
// "auth" parameter.
func ntfyURL(s string) (string, error) {
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" || strings.Trim(u.Path, "/") == "" {
		return "", errors.New("must be the address of an ntfy topic, such as https://ntfy.sh/my-topic")
	}
	if u.User != nil || hasExtras(s) {
		return "", errors.New("must not contain a user, a password or parameters; put an access token into a file and name the file in TAPESHELF_NTFY_TOKEN_FILE")
	}
	return s, nil
}

func smtpURL(s string) (string, error) {
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "smtps" && u.Scheme != "smtp") || u.Hostname() == "" || strings.Trim(u.Path, "/") != "" || hasExtras(s) {
		return "", errors.New("must be a mail server, such as smtps://user@smtp.example.org:465")
	}
	if _, hasPassword := u.User.Password(); hasPassword {
		return "", errors.New("must not contain a password; put it into a file and name the file in TAPESHELF_SMTP_PASSWORD_FILE")
	}
	return s, nil
}

// hasExtras says whether a URL has parameters or a fragment, even empty ones.
func hasExtras(s string) bool { return strings.ContainsAny(s, "?#") }

func mailAddress(s string) (string, error) {
	address, err := mail.ParseAddress(s)
	if err != nil || address.Address != s {
		return "", errors.New("must be one email address, such as you@example.org")
	}
	return s, nil
}

func timeOfDay(s string) (string, error) {
	t, err := time.Parse("15:04", s)
	if err != nil {
		return "", errors.New("must be a time of day, such as 23:00")
	}
	return t.Format("15:04"), nil
}

func timeOfDayOrOff(s string) (string, error) {
	if s == Off {
		return s, nil
	}
	at, err := timeOfDay(s)
	if err != nil {
		return "", errors.New("must be a time of day, such as 03:00, or off")
	}
	return at, nil
}

func capitalLetters(low, high int) func(string) (string, error) {
	return func(s string) (string, error) {
		if len(s) < low || len(s) > high || strings.Trim(s, "ABCDEFGHIJKLMNOPQRSTUVWXYZ") != "" {
			return "", fmt.Errorf("must have %d to %d letters from A to Z, in capitals", low, high)
		}
		return s, nil
	}
}

func oneOf(values ...string) func(string) (string, error) {
	return func(s string) (string, error) {
		for _, v := range values {
			if s == v {
				return s, nil
			}
		}
		return "", errors.New("must be " + strings.Join(values, " or "))
	}
}

var urlStart = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.-]*://`)

// serviceURLs splits a list of shoutrrr URLs, separated by commas or lines, and
// returns them with the part of each that is safe to show. URLs may contain
// commas themselves, as in telegram://token@telegram?chats=a,b. So a comma
// separates two URLs only when another URL starts after it.
func serviceURLs(list string) (urls, services []string, err error) {
	for line := range strings.Lines(list) {
		inURL := false
		for piece := range strings.SplitSeq(line, ",") {
			trimmed := strings.TrimSpace(piece)
			switch {
			case trimmed == "":
			case inURL && !urlStart.MatchString(trimmed):
				urls[len(urls)-1] += "," + strings.TrimRight(piece, " \t\r\n")
			default:
				urls = append(urls, trimmed)
				inURL = true
			}
		}
	}
	for i, u := range urls {
		service := urlStart.FindString(u)
		_, err := url.Parse(u)
		if err != nil || service == "" || strings.ContainsAny(u, " \t") {
			return nil, nil, fmt.Errorf("must be a list of URLs such as gotify://host/token, separated by commas; number %d is not one", i+1)
		}
		services = append(services, service+"…")
	}
	if len(urls) == 0 {
		return nil, nil, errors.New("must contain at least one URL")
	}
	return urls, services, nil
}

// notifyRules checks rules in JSON. Events that are missing get their rule from
// def, so a list that was stored before an event existed stays valid.
func notifyRules(raw []byte, def []NotifyRule) ([]NotifyRule, error) {
	var given []NotifyRule
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&given); err != nil || given == nil {
		return nil, errors.New("must be a list of rules with event, phone, email and min_job_seconds")
	}
	byEvent := map[NotifyEvent]NotifyRule{}
	for i, rule := range given {
		if _, twice := byEvent[rule.Event]; twice {
			return nil, fmt.Errorf("must have one rule for each event; number %d repeats an event", i+1)
		}
		if rule.MinJobSeconds < 0 {
			return nil, fmt.Errorf("must not have a negative min_job_seconds, as number %d does", i+1)
		}
		byEvent[rule.Event] = rule
	}
	result := make([]NotifyRule, 0, len(def))
	for _, rule := range def {
		if changed, ok := byEvent[rule.Event]; ok {
			rule = changed
			delete(byEvent, rule.Event)
		}
		result = append(result, rule)
	}
	if len(byEvent) > 0 {
		return nil, errors.New("must not have a rule for an unknown event")
	}
	return result, nil
}

// readSecretFile returns the trimmed content of a file. The path stays out of
// the error, because it is easy to put the secret itself into the variable.
func readSecretFile(path string) (string, error) {
	if !filepath.IsAbs(path) {
		return "", errors.New("must be the absolute path of a file that contains the secret, not the secret")
	}
	content, err := os.ReadFile(path)
	if err != nil {
		var pathError *os.PathError
		if errors.As(err, &pathError) {
			err = pathError.Err
		}
		if errors.Is(err, fs.ErrPermission) {
			return "", fmt.Errorf("names a file that cannot be read: %w. %s", err, ownerOfSecret(os.Geteuid()))
		}
		return "", fmt.Errorf("names a file that cannot be read: %w", err)
	}
	secret := strings.TrimSpace(string(content))
	if secret == "" {
		return "", errors.New("names an empty file")
	}
	return secret, nil
}

// ownerOfSecret says who has to own a file with a secret, for a program that runs as the user uid. Root
// in a container can lack the right to read the files of others, as in compose.agent.yml.
func ownerOfSecret(uid int) string {
	if uid == 0 {
		return `The file has to belong to root: use "sudo chown root:root" and "sudo chmod 600" on it, outside the container`
	}
	return fmt.Sprintf("This program runs as the user with the number %d, who has to be allowed to read the file", uid)
}

func singleLine(s string) (string, error) {
	if strings.ContainsAny(s, "\r\n") {
		return "", errors.New("names a file with more than one line")
	}
	return s, nil
}
