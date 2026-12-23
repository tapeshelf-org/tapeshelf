# The public demo

Demo mode on the internet, so that people can click through tapeshelf without installing anything: https://demo.tapeshelf.org, on [Fly.io](https://fly.io). "Demo mode" in [product.md](product.md#demo-mode) says what it shows. This page is for whoever runs it. It is not a way to run tapeshelf with real tapes.

What it says about Fly.io is from their documentation, read on 2026-12-22. The demo is online there since that day, at https://tapeshelf-demo.fly.dev; `demo.tapeshelf.org` leads there since 2026-12-23, with a `CNAME` record and a certificate that Fly.io got within minutes. What was seen there: the program could write to a new volume, the machine stopped 14 minutes after it had started, the count went on after that, and the first page after a stop took 2.3 seconds. What Fly.io bills was not compared with the count yet.

## What it costs

| What | Price | Here |
| --- | --- | --- |
| The machine, `shared-cpu-1x` with 256 MB | $2.19 for a month in which it never stops, in the cheapest region. Frankfurt costs more; their example of a machine with 1 GB is 15% above the one in Virginia | less than about $2.50, because it stops when nobody looks |
| A machine that is stopped | $0.15 for each GB of the image and month | about 1 cent |
| The volume with the count, 1 GB | $0.15 for each GB and month, also while the machine is stopped | $0.15 |
| Traffic to visitors | $0.02 for each GB in Europe and North America, $0.04 in Asia, Oceania and South America, $0.12 in Africa and India | see below |
| Addresses and the certificate | a shared IPv4 address, IPv6 and the first 10 certificates of an organization are free | nothing |

Sources: [prices](https://docs.fly.io/about/pricing), [billing](https://docs.fly.io/about/billing), [cost management](https://docs.fly.io/about/cost-management), [Free plan](https://docs.fly.io/about/free-plan).

**Fly.io has no hard limit for spending.** A spend alert sends an email at 90% and at 100% of an amount, and "doesn't stop your Machines or other resources, and it doesn't cap your bill". The Free plan covers $5 a month; above that, the organization moves to the plan Developer by itself, and the whole month is billed.

So the program has limits of its own, because traffic is the only cost that a stranger can drive up:

- **All answers together are at most 500 MB at once and then 500 KB a second** (`internal/web/demo/limit.go`). After that, everybody gets "The demo has too many visitors right now" until there is room again. A machine that has stopped begins with 500 MB again.
- **In a calendar month, in UTC, they are at most 100 GB** (`internal/web/demo/month.go`). After that, the demo is closed until the month ends: every address answers a short page with the date on which it opens again and a link to the repository. Only `/healthz` goes on working. At 500 KB a second, somebody needs more than two days to use up a month, or most of a day if the machine stops again and again in between.

| 100 GB to visitors in | Cost |
| --- | --- |
| Europe and North America | $2.00, and up to $0.60 for the way between the regions |
| Asia, Oceania and South America | $4.00, and $1.50 |
| Africa and India | $12.00, and $5.00 |

A month in which the demo reaches the limit costs about $5 with visitors from Europe: the traffic, the machine and the volume.

### How exact the count is

The program sees the bodies of its answers, and Fly.io bills what leaves its network; their documentation does not say how they measure it. So the program adds 6% to each body for the packets of TCP and TLS, and 5 KB to each answer for the headers and for a new connection with its certificate. The headers are really about 200 to 300 bytes, and most answers come over a connection that is open already. The proxy of Fly.io also compresses texts on the way to the visitor, and the count has them uncompressed: the first page of Everyday is 16 KB, or 4 KB with gzip. So the bill should have less than 100 GB for what the count calls 100 GB. The first visit, with scripts and styles, counts as 0.4 MB, which makes about 250,000 visits in a month.

It can also be too low, and nobody can say by how much: the program knows nothing about packets that are sent twice, about connections that are opened without a request, and about what the proxy of Fly.io answers by itself. What a visitor *sends* from another part of the world is billed between the regions, from $0.006 for each GB, and is not in the count either.

### What a closed demo still costs

- **The machine starts all the same.** The proxy of Fly.io does not know that the demo is closed, so a visitor starts a machine that has stopped, and it runs for some minutes. That is never more than the price of the machine in the table above.
- **A refusal is an answer too.** Without a limit, a flood of them could cost more than the 100 GB. So at most 5 a second have the page, after 50 at once, and every other one is empty and comes after 4 seconds. With the 40 requests at a time that `fly.toml` allows, that is at most 15 refusals a second. If somebody keeps that up for a whole month, it is 20 GB, or 200 GB if each of them opens a new connection and Fly.io bills that: $0.40 to $4 in Europe and North America, and up to $34 in the most expensive regions. `fly scale count 0` ends it.

### Where the count is

In the file `month.json` on a small volume, in the folder that `TAPESHELF_DEMO_TRAFFIC_DIR` names. Only `fly.toml` sets this variable. Without it, demo mode has no limit for the month and writes no file, as on your own computer.

- The program writes the file at the start, for each 100 MB, and when it stops. While it runs, the file says up to 100 MB more than what was sent. So after a crash, up to 100 MB count that were never sent, and nothing that was sent is forgotten.
- A file that is damaged or cannot be read counts as a month that is used up. While the file cannot be written, for example because the volume is missing, the demo is closed, says that something is wrong with its server, and tries again once a minute. The log says all of this: `fly logs`.
- A missing file is a new beginning at 0, because the first start has none. The log says that too.
- If the clock goes back to an earlier month, the count goes on until the later month ends. So a wrong clock can give one month too much, but not one after the other. If the clock was far in the future, the demo stays closed for long after 100 GB; reset the count then.
- Each machine would have its own volume and its own 100 GB. There must be only one.

What Fly.io says about volumes, read on 2026-12-22:

| Question | Answer |
| --- | --- |
| Who may write to a new volume? | Their documentation does not say. The program that starts every machine gives the root of the volume to the user of the image, here 65534 ([source, `chown` after the mount](https://github.com/superfly/init-snapshot/blob/public/src/bin/init/main.rs), as of 2024-04-11; [confirmed in their forum in 2021](https://community.fly.io/t/fly-volumes-getting-permission-denied/1773)). So the image needs no shell and no root. If that were not so, the demo would be closed at the first start, and the log would say why |
| What does it cost? | $0.15 for each GB and month, also while the machine is stopped or gone; 1 GB is the default size ([prices](https://docs.fly.io/about/pricing), [billing](https://docs.fly.io/about/billing)) |
| And the snapshots? | Daily ones are on by default; the first 10 GB are free, then $0.08 for each GB. They [can be off](https://docs.fly.io/volumes/snapshots), and are here |
| What does a stop or a deploy do to it? | Nothing. Only the root file system [begins anew](https://docs.fly.io/reference/configuration#persist_rootfs) |
| `fly scale count 0`? | The machine is gone, the volume [stays, without a machine, and can be used again](https://docs.fly.io/launch/scale-count) |
| `fly apps destroy`? | [Deletes the volume too](https://docs.fly.io/apps/delete) |
| Can it be lost? | It is on one disk of one computer. If [that fails](https://docs.fly.io/volumes/overview), the count is gone, and the demo does not run until there is a new volume |

## Put it online

You need [`fly`](https://docs.fly.io/flyctl/install), an account, and a clean checkout of this repository. Run everything in its root. `FLY_APP` is the name of the app, which must be free on all of Fly.io; `fly` reads the variable by itself.

```bash
fly auth login
export FLY_APP=tapeshelf-demo
fly billing alert set 5            # an email, not a limit
fly apps create "$FLY_APP"
fly volumes create traffic --region fra --size 1 --scheduled-snapshots=false --yes
fly deploy --ha=false \
  --env TAPESHELF_HOSTS="demo.tapeshelf.org,$FLY_APP.fly.dev" \
  --build-arg VERSION="$(git describe --always --dirty --abbrev=12)"
```

- The volume has the count of the traffic; `--yes` accepts that it is on only one computer. Create it once: a second one costs another $0.15 a month, and has a count of its own.
- `--ha=false` makes one machine. Without it, Fly.io makes two.
- `TAPESHELF_HOSTS` has the names under which the demo opens; under every other name it refuses. `fly.toml` has only the first one, so a deploy without this option works too, but not at `fly.dev`.
- If `fly` asks about a dedicated IPv4 address, say no: it costs $2 a month, and the demo does not need one.

Try it at `fly.dev` first:

```bash
curl -s "https://$FLY_APP.fly.dev/healthz"                                     # {"ok":true}
curl -sI "https://$FLY_APP.fly.dev/demo/everyday/" | grep -i -E 'HTTP|robots'  # 200, noindex
fly scale show                                                                 # one machine with 256 MB
fly volumes list                                                               # one volume, attached to that machine
fly logs --no-tail | grep 'counts its traffic'                                 # it can write the count
```

Then close all tabs, wait about fifteen minutes, and look at `fly status`: the machine must be `stopped`. Open the page again: it starts.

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

The same `fly deploy` as above, from a clean checkout of the commit that the demo should have, with `FLY_APP` set. To go back, check out the older commit and do the same. The only thing that the demo stores is the count of the traffic, and it goes on after a deploy.

## Reset the count

A new volume begins at 0. The bill does not: what was sent before is billed all the same. The image has no shell, so nobody can delete only the file.

```bash
fly scale count 0
fly volumes list                # shows the ID, such as vol_…
fly volumes destroy <ID>
fly volumes create traffic --region fra --size 1 --scheduled-snapshots=false --yes
```

Then the `fly deploy` from above. To allow another amount, change `monthLimit` in `internal/web/demo/month.go` and deploy; the count can stay.

## Take it down

```bash
fly scale count 0              # for a while: no machine is left. The fly deploy from above brings it back
fly apps destroy "$FLY_APP"    # for good, with its addresses, its certificate and its volume
```

After the first one, the volume stays and costs $0.15 a month, and the count goes on when the demo is back; check with `fly volumes list` that there is still only one. Before the second one, delete the DNS records of `demo.tapeshelf.org`. A name that points to an app that is gone could be taken over by somebody else.

## What a stranger can do

There is no sign-in, on purpose. Whoever opens the demo sees made-up data, and can change nothing, because there is nothing behind the pages: no catalog, no drive, no scan and no notifier. The image contains one file, the program. It has no shell and no other program to start, and its user can write only to the volume with the count, which no request can change other than by its own traffic.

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
| Downloading without end | the limits for the traffic above, and in the end the demo is closed for the rest of the month |
| Asking for `/healthz` without end | the same limit as for refusals. The check of Fly.io comes without the header `X-Forwarded-For`, which their proxy [adds to every request of a visitor](https://docs.fly.io/networking/request-headers), and always gets its answer |
| Another name that points to the demo | refused with 401, because it is not in `TAPESHELF_HOSTS` |
| `Remote-User`, `X-Forwarded-For` and similar | `TAPESHELF_TRUSTED_PROXY` is not set, so the program believes none of them. There are no users and no tokens |

**What remains:** somebody can keep the demo busy, or use up its traffic in some days, and then nobody else can use it for that time, at worst for the rest of the month. Fly.io says that it "isn't a DDoS Protection provider". If that happens, `fly scale count 0` ends it.

## Why the machine can sleep

Fly.io looks every few minutes whether the only machine of a region has any traffic, and stops it if not ([autostop](https://docs.fly.io/reference/fly-proxy-autostop-autostart)). An open event stream is a request that never ends, so one forgotten tab would keep the machine awake for as long as it is open. That is why the pages have none in demo mode, except with `TAPESHELF_DEV`, where the samples of `/dev/ui` change. Their documentation does not say whether the health check counts as traffic; the look at `fly status` above shows it.

## Search engines

`fly.toml` adds the header `X-Robots-Tag: noindex, nofollow` to every answer, so that nobody finds made-up tapes in a search. Remove that line and deploy to let search engines in. There is no `robots.txt`: a search engine that may not read a page does not see this header either.

## After the first run with a real drive

The box "Demo data" says that tapeshelf has never used a real tape drive (`DemoDataNote` in `internal/web/copy/copy.go`). Change it together with the same sentence in `docs/user`.
