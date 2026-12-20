package pack

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"strings"
	"sync"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/filemeta"
	"github.com/mikolajmikolajczyk/tapeshelf/internal/pipeline"
)

// Member is a file that should go into a pack.
type Member struct {
	Name string // the path below the storage folder, with the bytes of the NAS
	// Size is the room for it, as the catalog knows the file. If it needs more now, it
	// is left out with an ErrChanged, and Result.Source has the size for the next try.
	Size   int64
	Source pipeline.Source
	// Owner and Attributes go into the headers as they are here, and not as the file has
	// them when it is read. So the size of the pack is known before. Without an Owner, the
	// file belongs to root and has the mode 0644.
	Owner      *filemeta.Owner
	Attributes filemeta.Attributes
}

// Result is what came of one member.
type Result struct {
	Entry // the zero value with an error
	// Err is why the member is not on the tape. The errors are those of pipeline.Result.
	Err error
	// Source is the state of the file in which it was read, also if it was too large.
	Source pipeline.Stamp
}

const (
	// readers is how many members are read at the same time. A network share answers
	// several questions as fast as one.
	readers = 8
	// readAhead is how much they may have in memory, besides the member that is being
	// written. One member may be larger.
	readAhead = LargeFrom
	// shareGone is after how many files in a row that cannot be read the pack ends,
	// because the share is probably gone. A single one may have a damaged disk below it.
	shareGone = 5
)

// Pack is a source for pipeline.Write. It is made while it is written, and needs up to
// 32 MB of memory besides the buffer of the pipeline.
type Pack struct {
	members []Member
	size    int64

	mu      sync.Mutex
	results []Result // of the last time that it was read to its end
}

var _ pipeline.Source = (*Pack)(nil)

// New makes a pack of files, in their order. ItemRules.Split decides which ones.
func New(members []Member) (*Pack, error) {
	if len(members) == 0 {
		return nil, errors.New("a pack without files")
	}
	p := &Pack{members: members, size: EndSize}
	for _, m := range members {
		if m.Name == "." || !fs.ValidPath(strings.ToValidUTF8(m.Name, "?")) || strings.Contains(m.Name, "\x00") {
			return nil, fmt.Errorf("invalid name in a pack: %q", m.Name)
		}
		if m.Size < 0 || m.Size >= LargeFrom && len(members) > 1 {
			return nil, fmt.Errorf("%q with %d bytes cannot be in a pack with others", m.Name, m.Size)
		}
		p.size += EntrySize(m.Name, m.Size) + ExtraSize(m.Name, m.Attributes)
	}
	return p, nil
}

// Size is how large the pack is on the tape. Only if it has a single file, and that one
// has another size now, the pack has another one too.
func (p *Pack) Size() int64 { return p.size }

// Results says what came of each member, in their order. Call it with what pipeline.Write
// has said about the pack: without a pack on the volume, every member has an error.
func (p *Pack) Results(of pipeline.Result) []Result {
	p.mu.Lock()
	defer p.mu.Unlock()
	results := make([]Result, len(p.members))
	copy(results, p.results)
	if of.Err != nil {
		for i, r := range results {
			results[i] = Result{Err: cmp.Or(r.Err, of.Err), Source: r.Source}
		}
	}
	return results
}

func (p *Pack) publish(results []Result) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.results = results
}

// Open implements pipeline.Source.
func (p *Pack) Open() (pipeline.Content, error) {
	c := &content{p: p, results: make([]Result, len(p.members)), info: pipeline.Info{Size: p.size}}
	var err error
	if len(p.members) == 1 {
		err = c.openAlone()
	} else {
		// This finds a first member that can be read, and with it the device.
		err = c.next()
	}
	if err != nil {
		c.Close()
		return nil, err
	}
	c.info.Stamp.Size = c.info.Size // without a time, the volume takes that of now
	return c, nil
}

// content is an open pack. Its methods run on one goroutine, as pipeline.Content says.
type content struct {
	p       *Pack
	info    pipeline.Info
	results []Result

	now  io.Reader // the member that is being delivered, with its headers
	at   int64     // how much was delivered
	last bool      // only zeros follow

	ahead   []chan loaded // the next members, in their order
	inAhead int64
	started int // members, those in ahead too
	taken   int
	good    int
	failed  int // in a row, because they could not be read

	// alone is the file if there is only one. It is not read into memory.
	alone pipeline.Content
	sum   hash.Hash
}

func (c *content) Info() pipeline.Info { return c.info }

func (c *content) Read(p []byte) (int, error) {
	for {
		n, err := c.now.Read(p)
		c.at += int64(n)
		if n > 0 || err != io.EOF {
			if err == io.EOF {
				err = nil
			}
			return n, err
		}
		if c.last {
			return 0, io.EOF
		}
		if err := c.next(); err != nil {
			return 0, err
		}
	}
}

// Check has little to do: every member was checked right after it was read.
func (c *content) Check() error {
	if c.alone != nil {
		if err := c.alone.Check(); err != nil {
			return err
		}
		c.results[0].SHA256 = [sha256.Size]byte(c.sum.Sum(nil))
	}
	c.p.publish(c.results)
	return nil
}

func (c *content) Close() error {
	for _, l := range c.ahead {
		<-l
	}
	c.ahead = nil
	if c.alone != nil {
		return c.alone.Close()
	}
	return nil
}

// next goes on with the next member that can be read, or with the end.
func (c *content) next() error {
	for c.alone == nil && c.taken < len(c.p.members) {
		i := c.taken
		l := c.take()
		r := &c.results[i]
		r.Source, r.Err = l.info.Stamp, l.err
		if l.err != nil {
			if c.failed++; !errors.Is(l.err, pipeline.ErrUnreachable) {
				c.failed = 0
			}
			if c.failed == shareGone {
				return l.err
			}
			continue
		}
		c.failed = 0
		if c.good++; c.good == 1 {
			c.info.Device = l.info.Device
		}
		c.begin(i, l.info, bytes.NewReader(l.data))
		r.SHA256 = l.sum
		return nil
	}
	if c.good == 0 {
		c.p.publish(c.results)
		return c.results[0].Err
	}
	c.last = true
	c.now = io.LimitReader(zeros{}, c.info.Size-c.at)
	return nil
}

// begin goes on with a member, whose content comes from a reader.
func (c *content) begin(i int, info pipeline.Info, from io.Reader) {
	m, size := c.p.members[i], info.Size
	front := headers(m, size, info.Stamp.ModTime)
	c.results[i] = Result{Entry: Entry{Name: m.Name, Offset: c.at + int64(len(front)), Size: size}, Source: info.Stamp}
	c.now = io.MultiReader(bytes.NewReader(front), from, io.LimitReader(zeros{}, padded(size)-size))
}

func (c *content) openAlone() error {
	m := c.p.members[0]
	file, err := m.Source.Open()
	if err != nil {
		return err
	}
	c.alone, c.sum, c.good = file, sha256.New(), 1
	info := file.Info()
	c.info.Device = info.Device
	c.info.Size = EntrySize(m.Name, info.Size) + ExtraSize(m.Name, m.Attributes) + EndSize
	c.begin(0, info, io.TeeReader(&exactly{name: m.Name, from: file, left: info.Size}, c.sum))
	return nil
}

// loaded is a member in memory, or the reason why not.
type loaded struct {
	info pipeline.Info
	data []byte
	sum  [sha256.Size]byte
	err  error
}

// take waits for the next member, and lets the reading of those behind it begin.
func (c *content) take() loaded {
	for c.started < len(c.p.members) {
		m := c.p.members[c.started]
		if len(c.ahead) > 0 && (len(c.ahead) == readers || c.inAhead+m.Size > readAhead) {
			break
		}
		l := make(chan loaded, 1)
		go func() { l <- load(m) }()
		c.ahead = append(c.ahead, l)
		c.inAhead += m.Size
		c.started++
	}
	first := c.ahead[0]
	c.ahead = c.ahead[1:]
	l := <-first
	c.inAhead -= c.p.members[c.taken].Size
	c.taken++
	return l
}

func load(m Member) loaded {
	var l loaded
	l.err = func() error {
		file, err := m.Source.Open()
		if err != nil {
			return err
		}
		defer file.Close()
		l.info = file.Info()
		if padded(l.info.Size) > padded(m.Size) {
			return fmt.Errorf("%s: %w: it has grown to %d bytes", m.Name, pipeline.ErrChanged, l.info.Size)
		}
		l.data = make([]byte, l.info.Size)
		if _, err := io.ReadFull(&exactly{name: m.Name, from: file, left: l.info.Size}, l.data); err != nil {
			return err
		}
		l.sum = sha256.Sum256(l.data)
		return file.Check()
	}()
	if l.err != nil {
		l.data, l.err = nil, pipeline.SourceError(l.err)
	}
	return l
}

// exactly reads a file of a known size.
type exactly struct {
	name string
	from io.Reader
	left int64
}

func (e *exactly) Read(p []byte) (int, error) {
	if e.left == 0 {
		return 0, io.EOF
	}
	n, err := e.from.Read(p[:min(int64(len(p)), e.left)])
	e.left -= int64(n)
	if err == io.EOF {
		if err = nil; e.left > 0 {
			err = fmt.Errorf("%s: %w: it became shorter", e.name, pipeline.ErrChanged)
		}
	}
	return n, err
}

type zeros struct{}

func (zeros) Read(p []byte) (int, error) {
	clear(p)
	return len(p), nil
}

// SizeAfter returns how large a pack is if it ends with a member of this size at offset. It is
// for a catalog that is made from the list of files on a tape, which does not have the sizes of
// the packs.
func SizeAfter(offset, size int64) int64 { return offset + padded(size) + EndSize }
