package scsi

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// Exchange is one command with its answer, as the recorder writes it. The
// fixtures of the tests have the same format.
type Exchange struct {
	// Source says where a fixture comes from. The recorder leaves it empty.
	Source string `json:"source,omitempty"`
	// Synthetic marks a fixture that was written by hand.
	Synthetic bool `json:"synthetic,omitempty"`

	Command string   `json:"command"`
	CDB     hexBytes `json:"cdb"`
	In      int      `json:"in,omitempty"`
	Out     hexBytes `json:"out,omitempty"`

	Data   hexBytes `json:"data,omitempty"`
	Status byte     `json:"status"`
	Host   uint16   `json:"host_status"`
	Driver uint16   `json:"driver_status"`
	Sense  hexBytes `json:"sense,omitempty"`
	// Error is set if the command got no answer.
	Error string `json:"error,omitempty"`
}

// hexBytes is "12 00 00" in JSON.
type hexBytes []byte

func (b hexBytes) MarshalText() ([]byte, error) { return fmt.Appendf(nil, "% x", []byte(b)), nil }

func (b *hexBytes) UnmarshalText(text []byte) error {
	raw, err := hex.DecodeString(strings.Join(strings.Fields(string(text)), ""))
	*b = raw
	return err
}

// Record saves every following command and its answer to its own file in dir,
// for example 0001-inquiry.json. It creates dir, and it adds to files that are
// already there.
//
// The files contain serial numbers and the names of tapes. Use Redact, or
// go run ./tools/scsiredact, before one of them becomes a fixture.
func (d *Device) Record(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.t == nil {
		return &Error{Op: "record", Kind: ErrNoDevice, Detail: "the device is closed"}
	}
	d.t = &recorder{Transport: d.t, dir: dir}
	return nil
}

// recorder wraps a transport. Trouble with the files must not look like trouble
// with the tape, so Close reports it, not Do.
type recorder struct {
	Transport
	dir string
	seq int
	err error
}

func (r *recorder) Do(req Request) (Response, error) {
	resp, err := r.Transport.Do(req)
	x := Exchange{
		Command: commandName(req.CDB), CDB: req.CDB, In: req.In, Out: req.Out,
		Data: resp.Data, Status: resp.Status, Host: resp.Host, Driver: resp.Driver, Sense: resp.Sense,
	}
	if err != nil {
		x.Error = err.Error()
	}
	if werr := r.save(x); werr != nil && r.err == nil {
		r.err = fmt.Errorf("record %s: %w", x.Command, werr)
	}
	return resp, err
}

func (r *recorder) Close() error { return errors.Join(r.Transport.Close(), r.err) }

func (r *recorder) save(x Exchange) error {
	for {
		r.seq++
		// The number must be free whatever follows it.
		used, err := filepath.Glob(filepath.Join(r.dir, fmt.Sprintf("%04d-*.json", r.seq)))
		if err != nil {
			return err
		}
		if len(used) > 0 {
			continue
		}
		name := fmt.Sprintf("%04d-%s.json", r.seq, strings.ReplaceAll(strings.ToLower(x.Command), " ", "-"))
		err = WriteExchange(filepath.Join(r.dir, name), x)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		return err
	}
}

// ReadExchange reads a recorded file.
func ReadExchange(path string) (Exchange, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return Exchange{}, err
	}
	var x Exchange
	if err := json.Unmarshal(b, &x); err != nil {
		return Exchange{}, fmt.Errorf("%s: %w", path, err)
	}
	return x, nil
}

// WriteExchange creates a file that ReadExchange can read. It does not
// overwrite one.
func WriteExchange(path string, x Exchange) error {
	b, err := json.MarshalIndent(x, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(append(b, '\n'))
	return errors.Join(err, f.Close())
}
