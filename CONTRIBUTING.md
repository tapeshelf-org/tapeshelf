# Contributing

Reports of problems, corrections and ideas are welcome. One person maintains tapeshelf in their spare time, so an answer can take a while. A security problem does not go into an issue; see [SECURITY.md](SECURITY.md).

**Ask first about anything bigger** than a correction: a new feature, another behaviour, a new dependency, a change of the API or of what is on a tape. Open an issue with what you want to do and why, before you write the code. Much is decided already, with its reasons, in [docs/product.md](docs/product.md).

## Build and test

You need Go 1.26 or newer, `make` and `git`. No tape drive: there is a simulated one.

```bash
make run    # build it, and open http://localhost:8420
make test   # all tests
make ci     # everything that has to pass
```

[AGENTS.md](AGENTS.md#build--test) lists the programs that `make ci` needs besides, such as Chrome and FFmpeg. `make ci-linux` needs only Docker.

## A pull request

- `make ci` passes. GitHub runs it again.
- New behaviour comes with its tests, and with the change of the docs that describe it.
- The code follows [AGENTS.md](AGENTS.md): the package map, the conventions and what is forbidden. It is written for coding agents, and holds for people too. If you use an agent, read what it wrote before you send it.
- Code, texts and commit messages are in English.
- No private data: no names, paths, addresses or serial numbers of your own, also not in test data.

## Licence

tapeshelf is under the [AGPL-3.0-only](LICENSE). With a contribution you agree that it is published under the same licence, and say that you have the right to give it. You keep your copyright; there is no agreement to sign.
