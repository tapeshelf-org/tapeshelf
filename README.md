# tapeshelf

A self-hosted manager for a home LTO tape archive. One Docker container on your NAS decides what goes on which tape, writes and verifies LTFS tapes, keeps a catalog of every file ever archived, tracks where each copy physically is, and restores files.

This repository currently holds the design and the plan; no application code yet.

| Path | What |
| --- | --- |
| `CLAUDE.md` | context and conventions for Claude Code |
| `docs/product.md` | product spec and decisions |
| `docs/implementation-plan.md` | stack, architecture, repo layout, conventions, risks |
| `docs/api.md` | `/api/v1` specification |
| `design/screens/` | 35 static mockups; open `index.html` in a browser |
| `design/screenshots/` | full-page PNG of every screen |
