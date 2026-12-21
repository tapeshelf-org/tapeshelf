package main

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// envFile is the file with the variables of a server in a directory that a scenario of
// test/e2e has kept.
const envFile = "tapeshelf.env"

// realServer is the program, built from this repository, on the data that a scenario has kept.
type realServer struct {
	cmd     *exec.Cmd
	exited  chan error
	base    string // such as http://127.0.0.1:52011
	storage string // its storage folder
	bin     string // the directory of the program, which stop deletes
}

var listening = regexp.MustCompile(`msg=listening addr=(\S+)`)

// start builds the program and runs it with the variables in dir/tapeshelf.env, on a free port
// of 127.0.0.1. Its log goes to dir/server.log.
func start(dir string) (*realServer, error) {
	vars, err := readEnv(filepath.Join(dir, envFile))
	if err != nil {
		return nil, fmt.Errorf("%w; run TestAYear with TAPESHELF_E2E_KEEP first, as `make screenshots-year` does", err)
	}
	s := &realServer{exited: make(chan error, 1)}
	for _, v := range vars {
		if value, ok := strings.CutPrefix(v, "TAPESHELF_STORAGE_DIR="); ok {
			s.storage = value
		}
	}
	if s.bin, err = os.MkdirTemp("", "tapeshelf-screenshots-"); err != nil {
		return nil, err
	}
	program := filepath.Join(s.bin, "tapeshelf")
	build := exec.Command("go", "build", "-o", program, "./cmd/tapeshelf")
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	build.Stdout, build.Stderr = os.Stdout, os.Stderr
	if err := build.Run(); err != nil {
		return nil, errors.Join(fmt.Errorf("build the program: %w", err), os.RemoveAll(s.bin))
	}
	log, err := os.Create(filepath.Join(dir, "server.log"))
	if err != nil {
		return nil, errors.Join(err, os.RemoveAll(s.bin))
	}
	s.cmd = exec.Command(program)
	// Only the variables of the scenario, so that those of this shell change nothing.
	for _, v := range os.Environ() {
		if !strings.HasPrefix(v, "TAPESHELF_") {
			s.cmd.Env = append(s.cmd.Env, v)
		}
	}
	s.cmd.Env = append(append(s.cmd.Env, vars...), "TAPESHELF_LISTEN=127.0.0.1:0")
	output, err := s.cmd.StderrPipe()
	if err != nil {
		return nil, errors.Join(err, log.Close(), os.RemoveAll(s.bin))
	}
	if err := s.cmd.Start(); err != nil {
		return nil, errors.Join(err, log.Close(), os.RemoveAll(s.bin))
	}
	address := make(chan string, 1)
	go func() {
		lines := bufio.NewScanner(output)
		for lines.Scan() {
			fmt.Fprintln(log, lines.Text())
			if m := listening.FindStringSubmatch(lines.Text()); m != nil {
				select {
				case address <- m[1]:
				default:
				}
			}
		}
		s.exited <- errors.Join(s.cmd.Wait(), log.Close())
	}()
	select {
	case a := <-address:
		s.base = "http://" + a
		fmt.Println("The program runs on", s.base, "with the data in", dir)
		return s, nil
	case err := <-s.exited:
		return nil, errors.Join(fmt.Errorf("the program has ended: %v; see %s", err, filepath.Join(dir, "server.log")), os.RemoveAll(s.bin))
	case <-time.After(time.Minute):
		return nil, errors.Join(errors.New("the program does not listen after a minute"), s.stop())
	}
}

// stop ends the program as SIGTERM does, and kills it if it has not ended after 30 seconds.
func (s *realServer) stop() error {
	err := s.cmd.Process.Signal(os.Interrupt)
	select {
	case exit := <-s.exited:
		err = errors.Join(err, exit)
	case <-time.After(30 * time.Second):
		err = errors.Join(err, errors.New("the program did not stop; it was killed"), s.cmd.Process.Kill())
		<-s.exited
	}
	return errors.Join(err, os.RemoveAll(s.bin))
}

// readEnv returns the lines NAME=value of a file, without comments and empty lines.
func readEnv(name string) ([]string, error) {
	content, err := os.ReadFile(name)
	if err != nil {
		return nil, err
	}
	var vars []string
	for line := range strings.Lines(string(content)) {
		line = strings.TrimSpace(line)
		if line != "" && !strings.HasPrefix(line, "#") {
			vars = append(vars, line)
		}
	}
	return vars, nil
}
