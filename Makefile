.PHONY: gen gen-check golden-update contract-update lint lint-tools lint-rules test build image image-sources run ci
.PHONY: test-extended test-scale test-image test-vtl test-hw
.PHONY: screenshots screenshots-site screenshots-year ci-linux test-exporters hardware-comments released-databases release-notes

# Runs tiers within the limits in test/budget.yml. The clock starts before the
# tool is compiled, so that counts too. `exec` lets the tool receive the signals
# that make passes on. The tool needs no version, so a git problem must not stop
# its build.
testbudget = @started=$$(date +%s); go build -buildvcs=false -o bin/testbudget ./tools/testbudget && \
	exec ./bin/testbudget -started $$started

lint = @go build -buildvcs=false -o bin/lint ./tools/lint && ./bin/lint

build:
	CGO_ENABLED=0 go build -o bin/tapeshelf ./cmd/tapeshelf

# The production image, with LTFS and the media tools. The first build compiles
# LTFS. IMAGE and PLATFORM may be set on the command line. The name is not that of the
# published image, so that nobody takes one for the other.
image: IMAGE ?= tapeshelf/tapeshelf
image: PLATFORM ?= linux/amd64
image:
	docker build --platform $(PLATFORM) --tag $(IMAGE) \
		--build-arg VERSION=$$(git describe --always --dirty --abbrev=12) .

# The source of everything in that image, as an OCI artifact in the folder SOURCES, which must
# not exist yet: about 1.5 GB. The version of the image must be a commit in this repository.
image-sources: IMAGE ?= tapeshelf/tapeshelf
image-sources: SOURCES ?= bin/image-sources
image-sources:
	@mkdir -p bin
	go run ./tools/imagesources $(IMAGE) $(SOURCES)

# Development data stays in .dev, which git ignores. Variables that are already
# set win.
run: export TAPESHELF_DEV ?= 1
run: export TAPESHELF_DATA_DIR ?= $(CURDIR)/.dev/data
run: export TAPESHELF_STORAGE_DIR ?= $(CURDIR)/.dev/storage
run: export TAPESHELF_STAGING_DIR ?= $(CURDIR)/.dev/staging
run: build
	@mkdir -p .dev/data .dev/storage .dev/staging
	./bin/tapeshelf

# Regenerates all generated code. Generators are registered as //go:generate
# directives: sqlc in internal/store/store.go and templ in internal/web/server.go.
# The first run builds them.
# The old output goes first, because the output of a removed query file or
# template would stay behind. This cannot be a directive: go generate fails when a
# file disappears while it runs.
gen:
	find internal/store/gen -name '*.sql.go' -delete
	find internal/web -name '*_templ.go' -delete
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

# Writes what the templates render now to test/golden, and removes files that no
# test uses. Review the diff before you commit it.
golden-update: gen
	UPDATE_GOLDEN=1 go test -count=1 ./internal/web/...

# Adds what is new in internal/api/openapi.yaml to the copy of the frozen contract,
# internal/api/testdata/v1.txt. It refuses a change that breaks scripts; "The frozen
# contract" in AGENTS.md says what to do then.
contract-update:
	UPDATE_CONTRACT=1 go test -count=1 -run '^TestNothingFrozenChanges$$' ./internal/api

# Writes the databases of a release to internal/store/storetest/released, as TestAYear and the
# program of this commit leave them: make released-databases VERSION=v1.0.0. Later versions must
# open them, so it refuses a version that has its tag. The data goes through /tmp, because the
# paths of this computer would be in the databases.
released-databases:
	@set -e; \
	echo "$(VERSION)" | grep -Eq '^v[0-9]+\.[0-9]+\.[0-9]+$$' || { echo "Name the version that is to come, such as VERSION=v1.0.0. A release candidate has no databases of its own." >&2; exit 1; }; \
	if git rev-parse --quiet --verify "refs/tags/$(VERSION)" >/dev/null; then echo "$(VERSION) is released, so its databases never change." >&2; exit 1; fi; \
	dir=$$(mktemp -d /tmp/tapeshelf.XXXXXX); trap 'rm -rf "$$dir"' EXIT; \
	TAPESHELF_E2E_KEEP="$$dir" go test -count=1 -run '^TestAYear$$' ./test/e2e; \
	UPDATE_RELEASED="$(VERSION)" UPDATE_RELEASED_FROM="$$(sed -n 's/^TAPESHELF_DATA_DIR=//p' "$$dir/TestAYear/tapeshelf.env")" \
		go test -count=1 -run '^TestWriteTheDatabasesOfARelease$$' ./internal/store/storetest; \
	go test -count=1 -run '^(TestAnUpgradeKeepsWhatAReleaseHasWritten|TestWhatAnUpgradeLoses)$$' ./internal/store/storetest

# Prints the text that the GitHub release of a version gets, also before it has its tag:
# make release-notes VERSION=v1.0.0-rc2. It needs npm, which gets git-cliff.
release-notes:
	@go run ./tools/releasenotes $(VERSION)

# Renders screens in a headless browser and puts each next to its mockup in
# test/screenshots/index.html, to look at. Nothing compares the pictures.
screenshots:
	go run ./tools/screenshots

# The same pictures without the notice "Demo data", in test/screenshots-site, for the
# product site: `make sync-screenshots` there runs this.
screenshots-site:
	go run ./tools/screenshots -site

# The same with real data: TestAYear (test/e2e) keeps what it leaves in .year/, and the
# program runs on that; each page is next to its mockup and to demo mode in
# test/screenshots-year/index.html. "Scenarios" in AGENTS.md says how to keep another scenario.
screenshots-year:
	rm -rf .year
	TAPESHELF_E2E_KEEP=$(CURDIR)/.year go test -count=1 -run '^TestAYear$$' ./test/e2e
	go run ./tools/screenshots -year .year/TestAYear

# gofmt, templ fmt, go vet, staticcheck, the htmx upgrade check and the rules of
# tools/lint, all at the same time. "Lint rules" in AGENTS.md explains them. The
# htmx check is skipped when npm is missing.
lint:
	$(lint)

# The two parts of `make lint` that `make ci` runs as tiers of their own, so that
# the report shows the time of each. Here the htmx check is not skipped.
lint-tools:
	$(lint) -require-npm tools

lint-rules:
	$(lint) rules

# The same tests as in the gating suite, but with the test cache. The flags are those
# of raceFlags in tools/testbudget/suite.go.
test:
	go test -race '-gcflags=modernc.org/sqlite/lib=-race=false' '-gcflags=modernc.org/libc=-d=checkptr=0' '-gcflags=modernc.org/memory=-d=checkptr=0' ./...

# The tests that run exporters, with those in the folder EXPORTERS. make ci runs them with
# the copies in test/exporters. tapeshelf-org/exporters runs them with its own, against a
# pinned version of tapeshelf: make test-exporters EXPORTERS=../exporters
test-exporters: EXPORTERS ?= test/exporters
test-exporters:
	TAPESHELF_TEST_EXPORTERS=$(abspath $(EXPORTERS)) go test -count=1 \
		-run '^(TestTheSampleExporter.*|TestTheKit.*|TestThePythonFilesAreForPython39|TestTheExamplesOfExporters|TestTheExampleOfComposeForExporters|TestExporterCheck.*|TestTheExporterForRomM|TestTheFoldersOfRomM|TestWhatRomMCanDoWrong|TestWithTheExportersOfTheRepository)$$' \
		./cmd/tapeshelf ./test/e2e

# The gating suite: the tiers under `gating` in test/budget.yml, one after
# another. They include gen-check and lint. The first line says how many sentences
# of the docs for users still wait for the real drive; that fails nothing yet.
# TIERS runs only some of the tiers, and LIMITS names a file with other limits. GitHub runs
# each job that way ("Where it runs" in AGENTS.md):
# make ci-linux LINUX_RUN="make ci TIERS='gen lint rules' LIMITS=test/budget-github.yml"
# They count only on the command line, so that nothing in the environment makes a run smaller.
TIERS :=
LIMITS :=
ci:
	@echo "docs/user: $$(cat docs/user/*.md | grep -o '<!-- hardware:' | wc -l | tr -d ' ') sentences wait for the real drive; make hardware-comments lists them"
	$(testbudget) $(if $(LIMITS),-override $(LIMITS)) gating $(TIERS)

# The sentences of the docs for users that wait for the real drive ("Docs for users"
# in AGENTS.md), with their files and lines.
hardware-comments:
	@grep -n -o '<!-- hardware:[^>]*-->' docs/user/*.md || echo "none"

# `make ci` on Debian, in a container. It tests the files of the working tree, also
# those that are not committed, and changes none of them: the sources go in through
# a pipe, and the caches stay in a Docker volume. LINUX_RUN can be another command,
# such as 'go test ./internal/ontape', and LINUX_USER can be root. LINUX_FLAGS are
# for `docker run`, such as '--cpus 6 --memory 5g'.
# LINUX_CACHE can be the absolute path of a folder that belongs to the user in the
# container. .github/workflows/ci.yml runs this target.
ci-linux: LINUX_RUN ?= make ci
ci-linux: LINUX_USER ?= ci
ci-linux: LINUX_CACHE ?= tapeshelf-ci-$(LINUX_USER)
ci-linux: export GIT_INDEX_FILE := $(CURDIR)/bin/ci-linux-index
ci-linux:
	docker build --tag tapeshelf-ci test/linux
	@set -e; mkdir -p bin; \
	cp "$$(env -u GIT_INDEX_FILE git rev-parse --git-path index)" "$$GIT_INDEX_FILE"; \
	git add -A; tree=$$(git write-tree); \
	git archive "$$tree" | docker run --rm --interactive --init --user $(LINUX_USER) \
		--volume $(LINUX_CACHE):/cache $(LINUX_FLAGS) tapeshelf-ci $(LINUX_RUN)

# Checks that do not fit into the gating suite. "Test budget" in AGENTS.md says
# what belongs in each.
test-extended:
	$(testbudget) extended

test-scale:
	$(testbudget) extended scale

test-image:
	$(testbudget) extended image

test-vtl:
	$(testbudget) extended vtl

test-hw:
	$(testbudget) extended hw
