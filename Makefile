.PHONY: gen gen-check lint test build run ci

# The targets of `ci` run one after another even with -j, because gen-check
# may rewrite files that lint and test read.
.NOTPARALLEL:

build:
	CGO_ENABLED=0 go build -o bin/tapeshelf ./cmd/tapeshelf

run: build
	./bin/tapeshelf

# Regenerates all generated code. Generators are registered as //go:generate
# directives; there are none yet.
gen:
	go generate ./...

# Fails when `make gen` changes a file that git does not ignore. It compares the
# working tree before and after, so uncommitted work is fine. The temporary
# index leaves the real one alone.
gen-check:
	@set -e; \
	tmp=$$(mktemp -d); trap 'rm -rf "$$tmp"' EXIT; \
	cp "$$(git rev-parse --git-path index)" "$$tmp/index"; \
	snapshot() { GIT_INDEX_FILE="$$tmp/index" git add -A && GIT_INDEX_FILE="$$tmp/index" git write-tree; }; \
	before=$$(snapshot); \
	$(MAKE) --no-print-directory gen; \
	after=$$(snapshot); \
	if [ "$$before" != "$$after" ]; then \
		echo "Generated code was stale. 'make gen' changed these files; commit them:" >&2; \
		git diff --name-status "$$before" "$$after" >&2; \
		exit 1; \
	fi

# Hidden directories are skipped because .claude/worktrees holds other checkouts.
lint:
	@unformatted=$$(find . -path './.*' -prune -o -name '*.go' -exec gofmt -l {} +) || exit 1; \
	if [ -n "$$unformatted" ]; then \
		echo "These files need gofmt -w:" >&2; \
		echo "$$unformatted" >&2; \
		exit 1; \
	fi
	go vet ./...

test:
	go test ./...

ci: gen-check lint test
