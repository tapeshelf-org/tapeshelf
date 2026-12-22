module github.com/tapeshelf-org/tapeshelf

go 1.26.0

// Before 1.27, the race detector could crash a test on the fake clock
// (go.dev/issue/76691); "Gating tiers" in AGENTS.md has more. An older Go
// downloads this one. The go.mod of tools/staticcheck names the same.
toolchain go1.27.5

require (
	github.com/a-h/parse v0.0.42
	github.com/a-h/templ v0.3.1118
	github.com/boombuler/barcode v1.1.1
	github.com/chromedp/cdproto v0.161.4
	github.com/chromedp/chromedp v0.24.8
	github.com/klauspost/compress v1.20.5
	github.com/nicholas-fedor/shoutrrr v0.18.0
	github.com/santhosh-tekuri/jsonschema/v6 v6.0.3
	github.com/signintech/gopdf v0.39.1
	go.yaml.in/yaml/v4 v4.0.0
	golang.org/x/net v0.62.0
	golang.org/x/sys v0.50.0
	golang.org/x/text v0.43.0
	modernc.org/libc v1.80.1
	modernc.org/memory v1.12.1
	modernc.org/sqlite v1.64.0
)

require (
	github.com/dustin/go-humanize v1.1.0 // indirect
	github.com/eclipse/paho.golang v0.23.0 // indirect
	github.com/go-json-experiment/json v0.0.0-20260213210345-44df1a37e875 // indirect
	github.com/google/uuid v1.6.0 // indirect
	github.com/gorilla/websocket v1.5.3 // indirect
	github.com/mattn/go-colorable v0.1.16 // indirect
	github.com/mattn/go-isatty v0.0.24 // indirect
	github.com/ncruces/go-strftime v1.1.0 // indirect
	github.com/phpdave11/gofpdi v1.0.14-0.20211212211723-1f10f9844311 // indirect
	github.com/pkg/errors v0.8.1 // indirect
	github.com/remyoudompheng/bigfft v0.0.0-20230129092748-24d4a6f8daec // indirect
	golang.org/x/term v0.47.0 // indirect
	modernc.org/mathutil v1.7.1 // indirect
)
