package main

import (
	"bufio"
	"encoding/base64"
	"encoding/json"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/api"
)

// testNotification presses "Send a test" in a running program.
func testNotification(t *testing.T, addr, channel string) (result api.NotificationTest) {
	t.Helper()
	r, err := http.NewRequest("POST", "http://"+addr+"/api/v1/settings/notifications/test", strings.NewReader(`{"channel":"`+channel+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	r.Header.Set("Idempotency-Key", channel) // so that the answer is stored in the catalog
	res, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if err := json.NewDecoder(res.Body).Decode(&result); err != nil || res.StatusCode != http.StatusOK {
		t.Fatalf("%s: status %d, %v", channel, res.StatusCode, err)
	}
	return result
}

// mailServerWithoutTLS returns the address of a mail server that does not offer TLS, so it must
// not get the password.
func mailServerWithoutTLS(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				io.WriteString(conn, "220 mail.example.org\r\n")
				for lines := bufio.NewScanner(conn); lines.Scan(); {
					if strings.Contains(lines.Text(), "AUTH") {
						t.Errorf("the mail server without TLS got %q", lines.Text())
					}
					io.WriteString(conn, "250 mail.example.org\r\n")
				}
			}()
		}
	}()
	return ln.Addr().String()
}

// The program gets each secret from a file, sends it to its service, and leaves it
// neither in the log nor in the data directory.
func TestRunKeepsTheSecretsOfNotifications(t *testing.T) {
	const token, password, key = "tk_one", "pass/two", "key+three"
	var mu sync.Mutex
	var got []string
	services := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		got = append(got, r.Header.Get("Authorization")+" "+r.URL.String())
		mu.Unlock()
		if r.URL.Path != "/topic" {
			http.Error(w, "no access for "+r.URL.String(), http.StatusForbidden)
			return
		}
		w.Write([]byte(`{"event":"message"}`))
	}))
	defer services.Close()

	dir, secrets := t.TempDir(), t.TempDir()
	environ := append(environment("127.0.0.1:0", dir), "TAPESHELF_NTFY_URL="+services.URL+"/topic",
		"TAPESHELF_SMTP_URL=smtp://me@"+mailServerWithoutTLS(t), "TAPESHELF_MAIL_TO=you@example.org")
	for name, secret := range map[string]string{
		"TAPESHELF_NTFY_TOKEN_FILE": token, "TAPESHELF_SMTP_PASSWORD_FILE": password, "TAPESHELF_NOTIFY_URLS_FILE": "generic+" + services.URL + "/" + key,
	} {
		path := filepath.Join(secrets, name)
		if err := os.WriteFile(path, []byte(secret), 0o600); err != nil {
			t.Fatal(err)
		}
		environ = append(environ, name+"="+path)
	}

	log := &logWatcher{addr: make(chan string, 1)}
	var details string
	runWithLog(t, environ, log, func(addr string) {
		for channel, want := range map[string]bool{"ntfy": true, "email": false, "extra": false} {
			result := testNotification(t, addr, channel)
			if result.OK != want || result.Detail == "" {
				t.Errorf("%s: %+v, want ok: %v", channel, result, want)
			}
			details += result.Detail + "\n"
		}
	})
	mu.Lock()
	defer mu.Unlock()
	sent := strings.Join(got, "\n")
	if !strings.Contains(sent, base64.StdEncoding.EncodeToString([]byte(":"+token))) || !strings.Contains(sent, key) {
		t.Errorf("the services got %q, want the secrets", sent)
	}
	if !strings.Contains(details, "(status 403)") {
		t.Errorf("the details are %q", details)
	}

	texts := map[string]string{"the log": log.text.String(), "an answer": details}
	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err == nil && entry.Type().IsRegular() {
			content, readErr := os.ReadFile(path)
			texts[path], err = string(content), readErr
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(texts[filepath.Join(dir, "catalog.db")], "(status 403)") {
		t.Error("the answer is not in the catalog, so this test would not find a secret there")
	}
	for where, text := range texts {
		for _, secret := range []string{token, password, key, url.QueryEscape(password), url.QueryEscape(key), base64.StdEncoding.EncodeToString([]byte(":" + token))} {
			if strings.Contains(text, secret) {
				t.Errorf("%s has the secret %q", where, secret)
			}
		}
	}
}

// run would return an error if it waited for the message until its time is up.
func TestRunDoesNotWaitForAMessage(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	result := make(chan api.NotificationTest, 1)
	environ := append(environment("127.0.0.1:0", t.TempDir()), "TAPESHELF_NTFY_URL=http://"+ln.Addr().String()+"/topic")
	runUntilSIGTERM(t, environ, func(addr string) {
		go func() { result <- testNotification(t, addr, "ntfy") }()
		conn, err := ln.Accept() // and never answer
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { conn.Close() })
	})
	if got := <-result; got.OK || !strings.Contains(got.Detail, "tapeshelf is stopping") {
		t.Errorf("the answer is %+v", got)
	}
}
