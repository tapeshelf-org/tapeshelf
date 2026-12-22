# The public demo

Demo mode on the internet, so that people can click through tapeshelf without installing anything: https://demo.tapeshelf.org, on [Fly.io](https://fly.io). "Demo mode" in [product.md](product.md#demo-mode) says what it shows. This page is for whoever runs it. It is not a way to run tapeshelf with real tapes.

What it says about Fly.io is from their documentation, read on 2026-12-22. Nothing here has been tried there yet: the image was tried with Docker, with the memory of the machine, and `fly.toml` with `fly config validate --strict`.

## What it costs

| What | Price | Here |
| --- | --- | --- |
| The machine, `shared-cpu-1x` with 256 MB | $2.19 for a month in which it never stops, in the cheapest region. Frankfurt costs more; their example of a machine with 1 GB is 15% above the one in Virginia | less than about $2.50, because it stops when nobody looks |
| A machine that is stopped | $0.15 for each GB of the image and month | about 1 cent |
| Traffic to visitors | $0.02 for each GB in Europe and North America, $0.04 in Asia, Oceania and South America, $0.12 in Africa and India | see below |
| Addresses and the certificate | a shared IPv4 address, IPv6 and the first 10 certificates of an organization are free | nothing |

Sources: [prices](https://docs.fly.io/about/pricing), [billing](https://docs.fly.io/about/billing), [cost management](https://docs.fly.io/about/cost-management), [Free plan](https://docs.fly.io/about/free-plan).

**Fly.io has no hard limit for spending.** A spend alert sends an email at 90% and at 100% of an amount, and "doesn't stop your Machines or other resources, and it doesn't cap your bill". The Free plan covers $5 a month; above that, the organization moves to the plan Developer by itself, and the whole month is billed.

So the program has a limit of its own, because traffic is the only cost that a stranger can drive up: all answers together are at most 500 MB at once and then 500 KB a second (`internal/web/demo/limit.go`). Somebody who uses that up for a whole month causes 1.3 TB, which is $26 in Europe and North America. After that limit, everybody gets "The demo has too many visitors right now" until there is room again. Two things are outside of it: a machine that has stopped begins with 500 MB again, and what a visitor sends from another part of the world is billed between the regions, from $0.006 for each GB.

## Put it online

You need [`fly`](https://docs.fly.io/flyctl/install), an account, and a clean checkout of this repository. Run everything in its root. `FLY_APP` is the name of the app, which must be free on all of Fly.io; `fly` reads the variable by itself.

```bash
fly auth login
export FLY_APP=tapeshelf-demo
fly billing alert set 5            # an email, not a limit
fly apps create "$FLY_APP"
fly deploy --ha=false \
  --env TAPESHELF_HOSTS="demo.tapeshelf.org,$FLY_APP.fly.dev" \
  --build-arg VERSION="$(git describe --always --dirty --abbrev=12)"
```

- `--ha=false` makes one machine. Without it, Fly.io makes two.
- `TAPESHELF_HOSTS` has the names under which the demo opens; under every other name it refuses. `fly.toml` has only the first one, so a deploy without this option works too, but not at `fly.dev`.
- If `fly` asks about a dedicated IPv4 address, say no: it costs $2 a month, and the demo does not need one.

Try it at `fly.dev` first:

```bash
curl -s "https://$FLY_APP.fly.dev/healthz"                                     # {"ok":true}
curl -sI "https://$FLY_APP.fly.dev/demo/everyday/" | grep -i -E 'HTTP|robots'  # 200, noindex
fly scale show                                                                 # one machine with 256 MB
```

Then close all tabs, wait about ten minutes, and look at `fly status`: the machine must be `stopped`. Open the page again: it starts.

### The name demo.tapeshelf.org

```bash
fly certs add demo.tapeshelf.org
fly certs setup demo.tapeshelf.org   # shows the DNS records again
```

At the DNS provider of `tapeshelf.org`, add for the name `demo` **either** the record `CNAME` with the target that the command shows, **or** the records `A` and `AAAA` with the addresses that it shows. Fly.io recommends the second; the first goes on working if the addresses change. With `CNAME`, no other record may have this name. Then:

```bash
fly certs check demo.tapeshelf.org   # until the certificate is issued
curl -s https://demo.tapeshelf.org/healthz
```

Source: [custom domains](https://docs.fly.io/networking/custom-domain).

## Update it

The same `fly deploy` as above, from a clean checkout of the commit that the demo should have, with `FLY_APP` set. To go back, check out the older commit and do the same. The demo stores nothing, so nothing can be lost.

## Take it down

```bash
fly scale count 0              # for a while: no machine is left. fly deploy brings it back
fly apps destroy "$FLY_APP"    # for good, with its addresses and its certificate
```

Before the second one, delete the DNS records of `demo.tapeshelf.org`. A name that points to an app that is gone could be taken over by somebody else.

## What a stranger can do

There is no sign-in, on purpose. Whoever opens the demo sees made-up data, and can change nothing, because there is nothing behind the pages: no catalog, no drive, no scan and no notifier. The image contains one file, the program. It has no shell and no other program to start, and its user can write nowhere.

| Address | What it answers |
| --- | --- |
| `/`, and every address without a scenario | leads to Everyday; anything but `GET` is refused with 409 |
| `/demo/<scenario>/…` | the pages. The largest is about 125 KB, and none took longer than 40 ms on a Mac |
| buttons and forms there | 409, "This is demo data, so nothing happens." Three only compute something and answer with it: the preview of a collection, the choice of its items, and the test print of labels |
| `/demo/<scenario>/labels/test-print` | the only download: a PDF of 40 KB that is made in memory. The PDF of the labels and the backups of the catalog are refused |
| `/demo/<scenario>/static/…` | the scripts, styles and fonts, which are in the program |
| `/demo/<scenario>/events` | 404. Nothing changes in demo mode, so no page has an event stream |
| `/demo/<scenario>/dev/…` | 404. The pages for developers need `TAPESHELF_DEV`, which `fly.toml` does not set |
| `/api/…` | 404, "The API is off" |
| `/healthz` | `{"ok":true}`, under every name, for the check of Fly.io |

| Attempt | What stops it |
| --- | --- |
| A large form or file | The program reads 64 KB of it and ends the connection. Nothing goes to the disk |
| A form that arrives very slowly | The program waits 10 seconds for it |
| A very long address | more than 8 KB is refused with 414 |
| Many requests at once | `hard_limit` in `fly.toml`: 40 at a time, the rest waits at Fly.io or gets 503. With 40 at a time and a quarter of a processor, the program used up to 113 MB of the 256 MB. So the demo becomes slow, but does not crash |
| Many tabs or connections that stay open | No page keeps a request open, and Fly.io closes a quiet connection after 30 seconds (`idle_timeout`) |
| Downloading without end | the limit for the traffic above |
| Another name that points to the demo | refused with 401, because it is not in `TAPESHELF_HOSTS` |
| `Remote-User`, `X-Forwarded-For` and similar | `TAPESHELF_TRUSTED_PROXY` is not set, so the program believes none of them. There are no users and no tokens |

**What remains:** somebody can keep the demo busy or use up its traffic, and then nobody else can use it for that time. Fly.io says that it "isn't a DDoS Protection provider". If that happens, `fly scale count 0` ends it.

## Why the machine can sleep

Fly.io looks every few minutes whether the only machine of a region has any traffic, and stops it if not ([autostop](https://docs.fly.io/reference/fly-proxy-autostop-autostart)). An open event stream is a request that never ends, so one forgotten tab would keep the machine awake for as long as it is open. That is why the pages have none in demo mode, except with `TAPESHELF_DEV`, where the samples of `/dev/ui` change. Their documentation does not say whether the health check counts as traffic; the look at `fly status` above shows it.

## Search engines

`fly.toml` adds the header `X-Robots-Tag: noindex, nofollow` to every answer, so that nobody finds made-up tapes in a search. Remove that line and deploy to let search engines in. There is no `robots.txt`: a search engine that may not read a page does not see this header either.

## After the first run with a real drive

The box "Demo data" says that tapeshelf has never used a real tape drive (`DemoDataNote` in `internal/web/copy/copy.go`). Change it together with the same sentence in `docs/user`.
