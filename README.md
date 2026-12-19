# tapeshelf

A self-hosted manager for a home LTO tape archive. One Docker container on your NAS decides what goes on which tape, writes and verifies LTFS tapes, keeps a catalog of every file ever archived, tracks where each copy physically is, and restores files.

The design and the plan are finished. The application is at its start: it runs, answers `/healthz` and shows the sidebar and the setup wizard around empty pages.

```bash
make run                               # needs Go 1.26+; serves http://localhost:8420
docker compose -f compose.dev.yml up   # the same in a container, without LTFS
```

| Path | What |
| --- | --- |
| `CLAUDE.md` | context for Claude Code |
| `AGENTS.md` | package map, commands, conventions and forbidden list for coding agents |
| `cmd/`, `internal/` | the application |
| `docs/product.md` | product spec and decisions |
| `docs/implementation-plan.md` | stack, architecture, repo layout, conventions, risks |
| `docs/api.md` | `/api/v1` specification |
| `design/screens/` | 35 static mockups; open `index.html` in a browser |
| `design/screenshots/` | full-page PNG of every screen |
