package remote

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/tape"
)

// mounted is a volume on the side of the Agent.
type mounted struct {
	s       *session
	number  int64
	volume  tape.Volume
	spooled tape.Spooled // the same one, or nil
	mount   *call        // its answer gets every change
	// over is closed after Unmount.
	over      chan struct{}
	unmounted func() // closes it, and notes that nothing uses the drive any more

	mu     sync.Mutex
	calls  map[*call]bool // that use it now
	closed bool           // no more can come
	idle   chan struct{}  // closed when closed and without a call

	// The two below are full while somebody uses what comes after them. They are no mutexes, because
	// their holder waits for the drive and for the network.

	// holds is for the number of changes and what the main program knows of the files.
	holds chan struct{}
	sent  int64
	// unplaced are the files for which the main program has no position yet, in their order. before
	// is how many were in front of the first one, and marks how many were in front of each mark.
	unplaced []string
	before   int
	marks    []placedMark
	state    tape.SpoolState
	free     int64 // at the last answer about the room, as if nothing had come since the mount
	size     int64 // of the tape

	// asks is for the question how much room the tape has.
	asks chan struct{}
	got  atomic.Int64 // bytes of files
	told int64        // what got was then
}

type placedMark struct {
	mark  tape.Mark
	files int
}

// mount is the call that mounts a volume, and lasts until that is unmounted.
func (s *session) mount(c *call, d *offered) error {
	var args mountArguments
	if err := c.arguments(&args); err != nil {
		return err
	}
	u, err := s.a.begin(c.ctx, s, d, Unmounting)
	if err != nil {
		return err
	}
	defer s.a.end(u)
	mode := tape.ReadOnly
	switch {
	case args.Write:
		mode = tape.ReadWrite
	case args.NoEnd:
		mode = tape.ReadNoEnd
	}
	select {
	case d.mounting <- struct{}{}:
	case <-c.ctx.Done():
		return c.ctx.Err()
	}
	volume, err := d.Mount(c.ctx, mode)
	<-d.mounting
	if err != nil {
		return err
	}
	v := &mounted{
		s: s, number: s.a.number(), volume: volume, mount: c, over: make(chan struct{}), calls: map[*call]bool{},
		idle: make(chan struct{}), holds: make(chan struct{}, 1), asks: make(chan struct{}, 1),
	}
	// The call unmount answers before this one ends. Whoever has the answer can rely on it, and may
	// switch the computer off.
	v.unmounted = sync.OnceFunc(func() { s.a.end(u); close(v.over) })
	v.spooled, _ = tape.As[tape.Spooled](volume)
	s.a.mu.Lock()
	u.spooled = v.spooled
	s.a.mu.Unlock()
	s.mu.Lock()
	s.volumes[v.number] = v
	s.mu.Unlock()
	defer v.leave()

	if err := c.ready(mountedVolume{v.number, volume.Info(), v.spooled != nil}); err != nil {
		return err
	}
	v.askRoom()
	v.askSpool()
	if err := v.list(); err != nil {
		return err
	}
	watching, stop := context.WithCancel(c.ctx)
	var watch sync.WaitGroup
	watch.Go(func() { v.watch(watching) })
	defer watch.Wait()
	defer stop()
	var left <-chan struct{}
	if v.spooled != nil {
		left = v.spooled.Done()
	}
	select {
	case <-c.ctx.Done():
		return c.ctx.Err()
	case <-v.over:
	case <-left:
	}
	return nil
}

// leave ends the mount, if that has not happened yet.
func (v *mounted) leave() {
	v.s.mu.Lock()
	delete(v.s.volumes, v.number)
	v.s.mu.Unlock()
	v.mu.Lock()
	v.closed = true
	if len(v.calls) == 0 {
		close(v.idle)
	}
	for c := range v.calls {
		c.lose()
	}
	v.mu.Unlock()
	<-v.idle // what cannot be cancelled, such as a Sync, ends first
	select {
	case <-v.over:
		return
	default:
	}
	log := v.s.a.o.Log.With("volume", v.volume.Info().Name)
	const over = "the main program does not use the tape any more"
	if v.spooled == nil {
		log.Info(over + "; unmounting it")
		if err := v.volume.Unmount(); err != nil {
			log.Warn("a tape that nobody uses any more was not unmounted properly", "err", err)
		}
		return
	}
	if err := v.spooled.Leave(); err != nil {
		log.Error("the spool does not give the tape back", "err", err)
		return
	}
	select {
	case <-v.spooled.Done():
		return
	default:
		log.Info(over + "; it is unmounted when it has got the rest of the spool")
	}
	select {
	case <-v.spooled.Done():
		return
	case <-v.s.hurry:
	}
	if err := v.spooled.Stop(v.s.a.limit); err != nil && !errors.Is(err, tape.ErrUnmounted) {
		log.Warn("a tape that nobody uses any more was not unmounted properly", "err", err)
	}
	<-v.spooled.Done()
}

// enter lets a call use the volume. It is false when that is over.
func (v *mounted) enter(c *call) bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.closed {
		return false
	}
	v.calls[c] = true
	return true
}

func (v *mounted) exit(c *call) {
	v.mu.Lock()
	defer v.mu.Unlock()
	delete(v.calls, c)
	if v.closed && len(v.calls) == 0 {
		close(v.idle)
	}
}

func hold(turn chan struct{}) (release func()) {
	turn <- struct{}{}
	return func() { <-turn }
}

// say sends a change. It needs holds. An error means that the connection or the mount has ended, which
// everybody notices who has to.
func (v *mounted) say(c volumeChange) {
	v.sent++
	c.Number = v.sent
	_ = v.mount.send(change, c)
}

// filesAtOnce is how many files a change has at most. A path has up to 4 kB, and more as JSON.
const filesAtOnce = 100

// list sends all files.
func (v *mounted) list() error {
	defer hold(v.holds)()
	files, err := v.volume.List(v.s.a.limit)
	if err == nil && len(files) > mostFiles {
		return fmt.Errorf("the volume has %d files, and a drive in another computer can have at most %d", len(files), mostFiles)
	}
	if err != nil {
		v.say(volumeChange{Lost: encodeError(err)})
		return err
	}
	v.unplaced, v.before = nil, 0
	for first := true; first || len(files) > 0; first = false {
		part := files[:min(len(files), filesAtOnce)]
		files = files[len(part):]
		c := volumeChange{Begins: first, Complete: len(files) == 0, Files: make([]wireFile, len(part))}
		for i, f := range part {
			c.Files[i] = wireFileOf(f)
			v.expect(f)
		}
		if v.say(c); v.mount.ctx.Err() != nil {
			return v.mount.ctx.Err()
		}
	}
	for i := range v.marks { // nobody knows any more which of them were in front of it
		v.marks[i].files = len(v.unplaced)
	}
	return nil
}

// expect notes that a file has no position yet. It needs holds.
func (v *mounted) expect(f tape.File) {
	if f.Size > 0 && f.Position == (tape.Position{}) {
		v.unplaced = append(v.unplaced, f.Path)
	}
}

// place sends the positions of the first files in unplaced. Those without one stay there. It needs
// holds.
func (v *mounted) place(files int) {
	var placed []wireFile
	var waiting []string
	for _, path := range v.unplaced[:files] {
		f, err := v.volume.Stat(path)
		switch {
		case err != nil || f.Size == 0: // it is not there any more
		case f.Position == (tape.Position{}):
			waiting = append(waiting, path)
		default:
			placed = append(placed, wireFileOf(f))
		}
		if len(placed) == filesAtOnce {
			v.say(volumeChange{Files: placed})
			placed = nil
		}
	}
	if len(placed) > 0 {
		v.say(volumeChange{Files: placed})
	}
	v.before += files - len(waiting)
	v.unplaced = append(waiting, v.unplaced[files:]...)
}

// askSpool sends the state of the spool if it has changed, after the positions of the files that are
// safe.
func (v *mounted) askSpool() {
	if v.spooled == nil {
		return
	}
	defer hold(v.holds)()
	now := v.spooled.Spool()
	if now == v.state {
		return
	}
	safe := 0
	for len(v.marks) > 0 && v.marks[0].mark <= now.Safe {
		safe = min(len(v.unplaced), max(0, v.marks[0].files-v.before))
		v.marks = v.marks[1:]
	}
	v.place(safe)
	v.state = now
	v.say(volumeChange{Spool: &now})
}

// askRoom sends how much room the tape has.
func (v *mounted) askRoom() {
	defer hold(v.asks)()
	got := v.got.Load()
	v.told = got
	u, err := v.volume.Usage()
	defer hold(v.holds)()
	switch {
	case err == nil:
		v.size, v.free = u.Capacity, u.Free+got
		v.say(volumeChange{Usage: v.room()})
	case errors.Is(err, tape.ErrUnmounted):
	case tape.IsFinal(err):
		v.say(volumeChange{Lost: encodeError(err)})
	default:
		v.say(volumeChange{Unknown: encodeError(err)})
	}
}

// room is how much room the tape has if every byte since the last answer needs as much. To ask after
// each file would take too long, because LTFS does not answer while it writes an index. It needs
// holds.
func (v *mounted) room() *tape.Usage {
	return &tape.Usage{Capacity: v.size, Free: max(0, v.free-v.got.Load())}
}

// watch sends what changes without a call.
func (v *mounted) watch(ctx context.Context) {
	a := v.s.a
	spool, room := time.NewTicker(a.watch), time.NewTicker(a.usage)
	defer spool.Stop()
	defer room.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-spool.C:
			v.askSpool()
		case <-room.C:
			v.askRoom()
		}
	}
}

// handleVolumes adds the calls for volumes.
func (s *session) handleVolumes(handle func(string, func(*call) error)) {
	on := func(method string, f func(*call, *mounted) error) {
		handle("/volumes/{v}/"+method, func(c *call) error {
			n, _ := strconv.ParseInt(c.r.PathValue("v"), 10, 64)
			s.mu.Lock()
			v := s.volumes[n]
			s.mu.Unlock()
			if v == nil || !v.enter(c) {
				return tape.ErrUnmounted
			}
			defer v.exit(c)
			err := f(c, v)
			release := hold(v.holds)
			c.seen = v.sent
			release()
			return err
		})
	}
	spooled := func(f func(*call, *mounted) error) func(*call, *mounted) error {
		return func(c *call, v *mounted) error {
			if v.spooled == nil {
				return errors.New("the volume has no spool")
			}
			return f(c, v)
		}
	}
	on("create", func(c *call, v *mounted) error { return v.failed(v.create(c)) })
	on("open", func(c *call, v *mounted) error { return v.open(c) })
	on("digest", func(c *call, v *mounted) error { return v.digest(c) })
	on("remove", func(c *call, v *mounted) error {
		var args pathArguments
		if err := c.arguments(&args); err != nil {
			return err
		}
		if err := v.volume.Remove(args.Path); err != nil {
			return v.failed(err)
		}
		defer hold(v.holds)()
		v.say(volumeChange{Removed: args.Path})
		return nil
	})
	on("rename", func(c *call, v *mounted) error {
		var args renameArguments
		if err := c.arguments(&args); err != nil {
			return err
		}
		if err := v.volume.Rename(args.From, args.To); err != nil {
			return v.failed(err)
		}
		defer hold(v.holds)()
		v.say(volumeChange{Renamed: &args})
		if f, err := v.volume.Stat(args.To); err == nil { // the queue knows it by its old name
			if f.Position != (tape.Position{}) {
				// A spool has written it for that, and the main program may not know where.
				v.say(volumeChange{Files: []wireFile{wireFileOf(f)}})
			}
			v.expect(f)
		}
		return nil
	})
	on("sync", func(_ *call, v *mounted) error {
		if err := v.sync(); err != nil {
			return v.failed(err)
		}
		v.synced()
		return nil
	})
	on("label", func(c *call, v *mounted) error {
		var args labelArguments
		if err := c.arguments(&args); err != nil {
			return err
		}
		return v.failed(v.volume.SetLabel(args.Text))
	})
	on("unmount", func(_ *call, v *mounted) error {
		v.s.a.o.Log.Info("the main program unmounts the tape", "volume", v.volume.Info().Name)
		var short error
		if v.spooled != nil {
			if short = v.sync(); errors.Is(short, context.Canceled) {
				return short // the Agent stops, and leave gives the tape back
			}
		}
		err := v.volume.Unmount()
		if errors.Is(short, tape.ErrNoSpace) && !errors.Is(err, tape.ErrBusy) {
			err = short // a spool says that only once
		}
		if !errors.Is(err, tape.ErrBusy) {
			v.askSpool()
			v.unmounted()
		}
		return err
	})
	on("begin", spooled(func(c *call, v *mounted) error {
		var args beginArguments
		if err := c.arguments(&args); err != nil {
			return err
		}
		err := v.spooled.Begin(c.ctx, args.Key, args.Options)
		return errors.Join(err, v.again())
	}))
	on("mark", spooled(func(c *call, v *mounted) error {
		release := hold(v.holds)
		m, err := v.spooled.Mark()
		if err == nil && (len(v.marks) == 0 || v.marks[len(v.marks)-1].mark < m) {
			v.marks = append(v.marks, placedMark{m, v.before + len(v.unplaced)})
		}
		release()
		if err != nil {
			return v.failed(err)
		}
		c.value = m
		v.askSpool()
		return nil
	}))
	on("drain", spooled(func(c *call, v *mounted) error {
		if err := v.spooled.Drain(c.ctx); err != nil {
			return v.failed(err)
		}
		v.synced()
		return nil
	}))
	on("stop", spooled(func(c *call, v *mounted) error {
		c.finish() // it ends soon, and the file that the tape gets now is worth it
		err := v.spooled.Stop(c.ctx)
		if v.gone() {
			return err
		}
		return errors.Join(err, v.again())
	}))
	on("leave", spooled(func(_ *call, v *mounted) error {
		err := v.spooled.Leave()
		v.askSpool()
		return err
	}))
}

// sync is Sync. With a spool that can need hours, so it ends when the time of Shutdown is over, with
// context.Canceled.
func (v *mounted) sync() error {
	if v.spooled == nil {
		return v.volume.Sync()
	}
	return v.spooled.Drain(v.s.a.limit)
}

// gone reports whether the volume is unmounted or left.
func (v *mounted) gone() bool {
	_, err := v.volume.Usage()
	return errors.Is(err, tape.ErrUnmounted)
}

// again sends everything, because a call may have changed any file.
func (v *mounted) again() error {
	err := v.list()
	v.askSpool()
	v.askRoom()
	if v.mount.ctx.Err() != nil {
		return nil
	}
	return err
}

// failed is for the error of a call that changes something. After the ones that concern the whole
// volume, files that waited can be gone.
func (v *mounted) failed(err error) error {
	if err == nil {
		return nil
	}
	serious := errors.Is(err, tape.ErrNoSpace) || errors.Is(err, tape.ErrMedia) || tape.IsFinal(err) && !errors.Is(err, tape.ErrBusy)
	if serious {
		_ = v.list()
	}
	v.askSpool()
	release := hold(v.asks)
	stale := v.got.Load() != v.told // a file that was dropped takes no room in a spool
	release()
	if serious || stale {
		v.askRoom()
	}
	return err
}

// synced sends what a Sync has changed.
func (v *mounted) synced() {
	release := hold(v.holds)
	v.place(len(v.unplaced))
	release()
	v.askSpool()
	v.askRoom()
}

func (v *mounted) create(c *call) error {
	var args createArguments
	if err := c.arguments(&args); err != nil {
		return err
	}
	w, err := v.volume.Create(c.ctx, args.Path, args.Time.time())
	if err != nil {
		return err
	}
	if err := c.ready(nil); err != nil {
		w.Abort()
		return err
	}
	if err := c.receive(w, func(n int) { v.got.Add(int64(n)) }); err != nil {
		return err
	}
	defer hold(v.holds)()
	// The time is the one that the volume keeps. A spool can have lost the file already.
	if f, err := v.volume.Stat(args.Path); err == nil {
		v.say(volumeChange{Files: []wireFile{wireFileOf(f)}, Usage: v.room()})
		v.expect(f)
	}
	return nil
}

// read opens a file on the tape.
func (v *mounted) read(ctx context.Context, path string, offset, length int64) (io.ReadCloser, error) {
	if !fs.ValidPath(path) {
		return nil, missing(path)
	}
	return v.volume.Open(ctx, path, offset, length)
}

func (v *mounted) open(c *call) error {
	var args openArguments
	if err := c.arguments(&args); err != nil {
		return err
	}
	size := args.Length
	if f, err := v.volume.Stat(args.Path); err == nil && size < 0 {
		size = f.Size - args.Offset
	}
	r, err := v.read(c.ctx, args.Path, args.Offset, args.Length)
	if err != nil {
		return err
	}
	if err := c.ready(nil); err != nil {
		r.Close()
		return err
	}
	err = c.deliver(r, size)
	if closing := r.Close(); err == nil {
		err = closing
	}
	return err
}
