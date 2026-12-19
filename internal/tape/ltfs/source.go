package ltfs

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"sync"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/tape"
)

// OneDrive returns a source for drives.Registry that knows the drive under one device
// name. It keeps what belongs to a drive in a folder below stateDir with its serial
// number.
//
// The task tapeshelf-7yd.2 replaces it with one that finds all drives.
func OneDrive(device, stateDir string, log *slog.Logger) func(context.Context) ([]tape.Drive, error) {
	s := oneDrive{device: device, stateDir: stateDir, log: log, identify: Identify, create: NewDrive, finishLeftover: func(ctx context.Context, dir string) error {
		d, err := New(Config{Name: device, StateDir: dir, Log: log})
		if err != nil {
			return err
		}
		return d.FinishLeftover(ctx, filepath.Join(dir, mountDir))
	}}
	return s.find
}

type oneDrive struct {
	device, stateDir string
	log              *slog.Logger
	identify         func(device string) (tape.DriveInfo, error)
	create           func(DriveConfig) (*Drive, error)
	finishLeftover   func(ctx context.Context, stateDir string) error

	mu     sync.Mutex
	tidied bool
	drive  *Drive // nil before it was found
	missed bool   // the log says that there is none
}

// find identifies the drive once, and again after it was switched off, because another
// one may have its name then. It never opens the device while the drive is in use.
func (s *oneDrive) find(ctx context.Context) ([]tape.Drive, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.drive != nil {
		if !s.drive.isGone() {
			return []tape.Drive{s.drive}, nil
		}
		select {
		case <-s.drive.hands:
			defer s.drive.release()
		default:
			return []tape.Drive{s.drive}, nil
		}
	}
	if err := s.tidy(ctx); err != nil {
		return nil, err
	}
	info, err := s.identify(s.device)
	if err != nil {
		if s.drive != nil {
			return []tape.Drive{s.drive}, nil // its Status says that it is switched off
		}
		if errors.Is(err, tape.ErrDriveGone) {
			if !s.missed {
				s.log.Warn("the tape drive does not answer; looking for it from time to time", "device", s.device, "err", err)
			}
			s.missed = true
			return nil, nil
		}
		return nil, fmt.Errorf("identify the drive: %w", err)
	}
	if s.drive != nil && s.drive.info == info {
		return []tape.Drive{s.drive}, nil
	}
	if !serialForPath.MatchString(info.Serial) {
		return nil, fmt.Errorf("the drive %s has the serial number %q, which cannot be the name of a folder", s.device, info.Serial)
	}
	if info.Generation == 0 {
		s.log.Warn("the generation of the drive is unknown, so it can use no tape", "vendor", info.Vendor, "model", info.Model)
	}
	d, err := s.create(DriveConfig{Info: info, StateDir: filepath.Join(s.stateDir, info.Serial), Log: s.log})
	if err != nil {
		return nil, err
	}
	s.log.Info("found a drive", "serial", info.Serial, "vendor", info.Vendor, "model", info.Model,
		"firmware", info.Firmware, "generation", info.Generation, "device", s.device)
	s.drive = d
	return []tape.Drive{d}, nil
}

var serialForPath = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]*$`)

// tidy ends what an earlier tapeshelf left behind. An LTFS that still runs keeps the
// device for itself, so not even the serial number of the drive could be read.
func (s *oneDrive) tidy(ctx context.Context) error {
	if s.tidied {
		return nil
	}
	entries, err := os.ReadDir(s.stateDir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		err := s.finishLeftover(ctx, filepath.Join(s.stateDir, e.Name()))
		if errors.Is(err, ErrIndexNotWritten) {
			s.log.Error("the last index of an earlier mount is not on the tape", "drive", e.Name(), "err", err)
		} else if err != nil {
			return fmt.Errorf("a tape is still mounted from before the start: %w", err)
		}
	}
	s.tidied = true
	return nil
}

// isGone reports whether the last look found no drive and nothing uses it now.
func (d *Drive) isGone() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.gone != nil && d.user == "" && d.volume == nil
}
