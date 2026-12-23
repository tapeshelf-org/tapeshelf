package main

import (
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/tapeshelf-org/tapeshelf/internal/app/simulator"
	"github.com/tapeshelf-org/tapeshelf/internal/config"
	"github.com/tapeshelf-org/tapeshelf/internal/tape"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/ltfs"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/remote"
	"github.com/tapeshelf-org/tapeshelf/internal/tape/spool"
)

// agentSerial is the serial number of the simulated drive of the agent. It differs from that of
// tapeshelf, so both can run on one computer.
const agentSerial = simulator.Serial + "-AGENT"

// What the agent waits for at its end. Docker waits for 10 minutes with the stop_grace_period of
// compose.agent.yml. After the first limit, what runs is cancelled; only a sync of LTFS that cannot
// be cancelled takes longer.
const agentFinishes = 5 * time.Minute

// driveAgent serves the tape drives of this computer to tapeshelf on another one, until SIGINT or
// SIGTERM; see docs/drive-agent.md. It opens no database and no port.
func driveAgent(environ []string, logOutput io.Writer) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// After the first signal, a second one kills the process immediately.
	context.AfterFunc(ctx, stop)

	log := slog.New(slog.NewTextHandler(logOutput, nil))
	cfg, err := config.LoadAgent(environ)
	if err != nil {
		return err
	}
	server, err := url.Parse(cfg.Agent.Server.Value)
	if err != nil {
		return err // config has checked it
	}
	installed, err := ltfsVersion(ctx)
	if err != nil && !cfg.Dev.Value {
		log.Warn("tapes cannot be used", "reason", err)
	}
	log.Info("versions", "tapeshelf", buildVersion(), "ltfs", installed)

	dir := cfg.Agent.SpoolDir.Value
	// A spool that cannot be used leaves the drives without one, and spool.Drive.Room says why.
	if err := os.MkdirAll(dir, 0o700); err != nil {
		log.Warn("the drives have no spool", "variable", cfg.Agent.SpoolDir.EnvVar, "err", err)
	}
	find, err := agentDrives(cfg, dir, log)
	if err != nil {
		return err
	}
	var power remote.PowerSwitch // not a nil PowerFolder, which would allow it
	if dir := cfg.Agent.PowerOffDir.Value; dir != "" {
		power = remote.PowerFolder(dir)
	}
	name, _ := os.Hostname()
	agent := remote.NewAgent(remote.AgentOptions{
		Computer: remote.Computer{Name: name, Version: buildVersion(), LTFS: installed, Start: cmp.Or(bootID(), "process "+rand.Text())},
		Drives:   spool.Around(find, spool.Options{Dir: dir, Size: int64(cfg.Agent.SpoolGB.Value) * 1e9, Log: log}),
		Power:    power,
		Log:      log,
	})
	health := startHealth(log)
	defer health.stop()
	ran := make(chan struct{})
	go func() {
		defer close(ran)
		agent.Run(ctx, remote.Reach{Server: server, Token: cfg.Secrets.AgentToken.Reveal(), Program: "tapeshelf/" + buildVersion(), Status: health.set})
	}()
	<-ctx.Done()
	log.Info("stopping: the tapes get what they have, and the rest stays in the spool")
	limit, cancel := context.WithTimeout(context.Background(), agentFinishes)
	defer cancel()
	agent.Shutdown(limit)
	<-ran
	log.Info("stopped")
	return nil
}

// agentDrives returns the source of the drives of this computer.
func agentDrives(cfg *config.Config, spoolDir string, log *slog.Logger) (func(context.Context) ([]tape.Drive, error), error) {
	if cfg.Dev.Value {
		dir := cfg.DevDriveDir.Value
		if cfg.DevDriveDir.Source == config.FromDefault {
			dir = filepath.Join(spoolDir, "dev-drive")
		}
		sim, err := simulator.OpenFor(dir, tape.Generation(cfg.DevDriveGeneration.Value), agentSerial)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", cfg.DevDriveDir.EnvVar, err)
		}
		log.Warn("the drive agent serves a simulated drive", "variable", cfg.Dev.EnvVar)
		return sim.Find, nil
	}
	// What LTFS has left after a crash is found again after a restart, as long as the spool stays.
	return ltfs.Discover(cfg.DriveDevice.Value, filepath.Join(spoolDir, "ltfs"), log), nil
}

// The health of the agent is in a file, because it has no port: Docker runs tapeshelf healthcheck in the
// same container, which reads it.
var agentHealthFile = filepath.Join(os.TempDir(), "tapeshelf-drive-agent")

// agentStale is how old the file may become. The agent writes it every agentBeat.
const (
	agentBeat  = 30 * time.Second
	agentStale = 2 * time.Minute
)

// health writes the file of agentHealthFile.
type health struct {
	log  *slog.Logger
	file string
	done chan struct{}
	ran  sync.WaitGroup

	mu    sync.Mutex
	state string
}

func startHealth(log *slog.Logger) *health {
	h := &health{log: log, file: agentHealthFile, done: make(chan struct{}), state: "connecting"}
	h.write()
	h.ran.Go(func() {
		tick := time.NewTicker(agentBeat)
		defer tick.Stop()
		for {
			select {
			case <-h.done:
				return
			case <-tick.C:
				h.write()
			}
		}
	})
	return h
}

// set is told nil when the agent has a connection, and else why not. Only a refusal is unhealthy:
// tapeshelf may be away for a while, which the agent cannot change.
func (h *health) set(err error) {
	state := "connected"
	if refused, ok := errors.AsType[*remote.Refused](err); ok {
		state = fmt.Sprintf("refused with %d %s: %s", refused.Status, refused.Code, refused.Message)
	} else if err != nil {
		state = "connecting: " + err.Error()
	}
	h.mu.Lock()
	h.state = state
	h.mu.Unlock()
	h.write()
}

func (h *health) write() {
	h.mu.Lock()
	defer h.mu.Unlock()
	temporary := h.file + ".new"
	err := os.WriteFile(temporary, []byte(h.state+"\n"), 0o600)
	if err == nil {
		err = os.Rename(temporary, h.file)
	}
	if err != nil {
		h.log.Warn("cannot write the health of the agent", "err", err)
	}
}

func (h *health) stop() {
	close(h.done)
	h.ran.Wait()
	_ = os.Remove(h.file)
}

// agentHealthyAt says whether the agent that writes file runs and is not refused.
func agentHealthyAt(file string, now time.Time) error {
	info, err := os.Stat(file)
	if err != nil {
		return fmt.Errorf("the drive agent does not run: %w", err)
	}
	if age := now.Sub(info.ModTime()); age > agentStale {
		return fmt.Errorf("the drive agent has not said anything for %s", age.Round(time.Second))
	}
	state, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	if text := strings.TrimSpace(string(state)); strings.HasPrefix(text, "refused") {
		return errors.New(text)
	}
	return nil
}
