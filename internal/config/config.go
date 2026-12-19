// Package config reads the application's settings from environment variables.
package config

// ListenVar is the environment variable that holds the listen address.
const ListenVar = "TAPESHELF_LISTEN"

// DefaultListen is the listen address when ListenVar is unset or empty.
const DefaultListen = ":8420"

// Config holds the settings the process starts with.
type Config struct {
	// Listen is the TCP address of the HTTP server, as host:port.
	Listen string
}

// FromEnv builds a Config. Callers pass os.Getenv; tests pass a fake.
func FromEnv(getenv func(string) string) Config {
	cfg := Config{Listen: getenv(ListenVar)}
	if cfg.Listen == "" {
		cfg.Listen = DefaultListen
	}
	return cfg
}
