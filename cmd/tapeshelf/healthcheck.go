package main

import (
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/config"
)

// healthcheck asks the server that runs with the same environment whether it is
// alive. Docker runs it, because the image has no curl. In the container of a drive
// agent, it asks the agent.
func healthcheck(environ []string) error {
	if slices.ContainsFunc(environ, func(entry string) bool {
		name, value, _ := strings.Cut(entry, "=")
		return name == "TAPESHELF_AGENT_SERVER" && strings.TrimSpace(value) != ""
	}) {
		return agentHealthyAt(agentHealthFile, time.Now())
	}
	cfg, err := config.Load(environ)
	if err != nil {
		return err
	}
	// Without the proxy that the environment may name.
	client := http.Client{Transport: &http.Transport{}, Timeout: 3 * time.Second}
	res, err := client.Get("http://" + localAddress(cfg.Listen.Value) + "/healthz")
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("/healthz answered %s", res.Status)
	}
	return nil
}

// localAddress returns the address at which this machine reaches a server that
// listens on listen. config has checked its form.
func localAddress(listen string) string {
	host, port, _ := net.SplitHostPort(listen)
	if ip, err := netip.ParseAddr(host); host == "" || err == nil && ip.IsUnspecified() {
		host = "127.0.0.1"
		if ip.Is6() {
			host = "::1"
		}
	}
	return net.JoinHostPort(host, port)
}
