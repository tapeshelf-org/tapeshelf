# Install tapeshelf

This page is for somebody who has a NAS with Docker and an LTO drive, and has never seen this project. Do the steps in their order. Each one says what you should see afterwards.

| Section | What it is about |
| --- | --- |
| [What you need](#what-you-need) | the NAS, the drive, and room on the disks |
| [Install](#install) | nine steps; steps 6, 7 and 8 can wait |
| [Sign-in through a reverse proxy](#sign-in-through-a-reverse-proxy) | Until you do this, everybody in your network can do everything. |
| [Tokens for scripts](#tokens-for-scripts) | what each scope allows |
| [A drive in another computer](#a-drive-in-another-computer) | for a drive that is not in the NAS |
| [A server without a drive of its own](#a-server-without-a-drive-of-its-own) | what the container then does not need |
| [What the container may do](#what-the-container-may-do) | its rights on the NAS, and what each one is for |
| [All variables](#all-variables) | each setting of `compose.yml`, with its default |
| [Where your data is](#where-your-data-is) | what tapeshelf keeps, and what happens if you lose it |
| [Restore the catalog from a backup](#restore-the-catalog-from-a-backup) | after a broken disk, or on another NAS; also from a tape |
| [Upgrade, and go back](#upgrade-and-go-back) | to a newer version, and back to the old one |
| [Stop tapeshelf](#stop-tapeshelf) | for a while, or for good |
| [If something does not work](#if-something-does-not-work) | messages and what to do about them |

## What you need

- **A NAS or another computer with Linux** and an x86-64 processor, on which you may run commands as root.
- **Docker** with Compose 2 or newer. Compose comes with the packages of Docker. The packages of Debian have it apart: `sudo apt install docker.io docker-compose`.
- **A tape drive** of LTO-5 or newer, from HP, HPE, IBM or Quantum, on SAS or Fibre Channel. An LTO-10 drive has to be from IBM. Older drives and tapes cannot use LTFS, in which tapeshelf keeps everything. You can install tapeshelf without it and connect it later.
- **Memory:** 4 GB that are free. tapeshelf takes up to 2 GB of them for each drive, and only while it writes a tape. The page Drives, or `TAPESHELF_BUFFER_MB`, changes that.
- **A local disk** for the catalog. A network share does not work, because SQLite cannot lock files there. The catalog takes about 300 bytes for each of your files. If a collection has an exporter ([product.md](product.md#summaries), "Summaries"), add twice the room of its pictures, which is at most 4 GiB for each such collection, because the new ones can arrive before the old ones were made small. After that, about 30 KB stay for each picture. An answer is refused if it would leave less free than the catalog takes and 2 GB more, and no previews of photos are made then.
- **Room for one whole tape on a disk**, from 1.5 TB for LTO-5 to 18 TB for LTO-9, if you want to copy tapes with only one drive. A small folder is enough for the beginning.
- **With LTO-8 or newer and a network of one gigabit: a fast disk for `staging`.** Such a drive cannot write slowly enough for the 110 MB/s of the network. So the files go through a buffer in `staging`, of up to 100 GB (`TAPESHELF_STAGING_GB`), which is filled while it is emptied to the tape. The disk has to read faster than 112 MB/s for LTO-8, 177 for LTO-9 and 162 for LTO-10 to keep the tape running, and at best while it is written, which an SSD does; many hard disks do not. LTO-5 to LTO-7 take files directly from the network. If your data is on disks in the same computer, look at the step Storage of the setup: it measures them.
- **1.1 GB** for the image, where Docker keeps its files. About 290 MB of that are downloaded.

## Install

If Docker answers `permission denied`, put `sudo` in front of every `docker`.

### 1. Look at the NAS

Open a shell on the NAS:

```bash
uname -m
docker compose version
ls -l /dev/fuse
```

You should see `x86_64`, a version number, and one line for `/dev/fuse`. If `/dev/fuse` is missing, run `sudo modprobe fuse`.

With a tape drive, also load the module through which LTFS reaches it. Switch the drive on first:

```bash
sudo modprobe sg
grep -lx 1 /sys/class/scsi_generic/*/device/type
```

The second command prints a line for each tape drive, such as `/sys/class/scsi_generic/sg3/device/type`. If it prints nothing or `No such file or directory`, the NAS does not see the drive: check the power and the cable. Disks also have an `sg` device, and the command leaves them out.

To load the module also after the next start of the NAS, before Docker starts the container:

```bash
echo sg | sudo tee /etc/modules-load.d/tapeshelf.conf
```

### 2. Get the image

```bash
docker pull ghcr.io/tapeshelf-org/tapeshelf:v1.0.0-rc2
docker run --rm ghcr.io/tapeshelf-org/tapeshelf:v1.0.0-rc2 tapeshelf version
```

The last command should print two lines:

```
tapeshelf v1.0.0-rc2
LTFS 2.4.9.0
```

You need no account. There is no `latest`: an older version cannot open the database of a newer one, so you choose when to change; see [Upgrade, and go back](#upgrade-and-go-back).

The image is for x86-64 only (`linux/amd64`). On a computer with an ARM processor, such as a Raspberry Pi, Docker warns that the platform does not match, and the program ends with `exec format error`. There is no image for ARM, and nobody has tried a real drive there.

**To build the image yourself**, which nobody has to, you need Buildx (`sudo apt install docker-buildx` with the packages of Debian), about 5 GB of room, and the internet for Debian, Go and the source of LTFS. It takes some minutes the first time, because it compiles LTFS: four on a fast computer, and more on a small NAS. Get the source, and go into its folder, the one with the file `Dockerfile`:

```bash
docker build --platform linux/amd64 --tag tapeshelf/tapeshelf \
  --build-arg VERSION="$(git describe --always --dirty --abbrev=12)" .
docker run --rm --pull never tapeshelf/tapeshelf tapeshelf version
```

`make image` does the same as the first command, if you have `make`. The version is only a text for you: the log, the pages and the README on each tape show it, and nothing depends on it. In step 4, write these two lines in place of the line `image:`:

```yaml
    image: tapeshelf/tapeshelf
    pull_policy: never
```

`never` keeps Docker from looking for this name on the internet, where it does not belong to us. Do not give your own image the name of the published one, or you cannot tell which of them runs.

If the NAS is too slow for the build or has no room, build on another computer with the first command, also on one with an ARM processor, and send the image over with `docker save tapeshelf/tapeshelf | ssh nas docker load`. It ends with `Loaded image: tapeshelf/tapeshelf:latest`.

### 3. Make the folders

```bash
sudo mkdir -p /srv/tapeshelf/data /srv/tapeshelf/staging
cd /srv/tapeshelf
```

| Folder | For |
| --- | --- |
| `data` | the catalog. On a local disk of the NAS, best on an SSD |
| `staging` | room to copy tapes, and the buffer for files from slow sources; tapeshelf says so if one of your folders needs it, with the steps. To copy a tape with one drive, it needs as much free space as the tape has data and about 100 GB more: 1.5 TB for a full LTO-5 tape. It may be a hard disk |

They can be anywhere else. Then use your paths in the next step too. All commands from here on are for the folder `/srv/tapeshelf`.

### 4. Write compose.yml

Create the file `/srv/tapeshelf/compose.yml` with this content. The page Storage of the setup shows the same example.

```yaml
services:
  tapeshelf:
    image: ghcr.io/tapeshelf-org/tapeshelf:v1.0.0-rc2
    restart: unless-stopped
    ports:
      - "8420:8420"
    stop_grace_period: 10m  # for the index of a tape
    cap_drop: [ALL]
    cap_add: [SYS_ADMIN, DAC_OVERRIDE, CHOWN, FOWNER]
    security_opt:
      - apparmor:unconfined  # to mount tapes
    devices:
      - /dev/fuse
    device_cgroup_rules:
      - "c 9:* rmw"   # tape drives
      - "c 21:* rmw"  # sg, drive logs
    volumes:
      - /dev:/dev
      - /srv/tapeshelf/data:/data
      - /srv/tapeshelf/staging:/staging
      - /mnt/nas/photos:/storage/photos:ro
      - /mnt/nas/projects:/storage/projects:ro
      # add more under /storage/…
    environment:
      TZ: Europe/Berlin  # your time zone
      # TAPESHELF_DRIVE_DEVICE: auto  # finds the tape drive
```

Change these lines:

- **`/mnt/nas/photos` and `/mnt/nas/projects`** are examples of folders with files that you want to archive. Put your own on the left. Choose a name for each on the right, under `/storage`. Keep `:ro`, so that tapeshelf cannot change your files.
- **`/srv/tapeshelf/data` and `/srv/tapeshelf/staging`** are folders of tapeshelf's own. Keep them apart from the folders under `/storage` and from each other: not one of them, not inside one, and none of those inside them. tapeshelf writes and deletes files in its own folders, and does not start otherwise; the log says which folders overlap. The folder for the backups of the catalog must be apart from these two in the same way. If it is in a share that you also mount whole under `/storage`, the step Storage of the setup shows where, as far as it can tell, and has a button to leave it out.
- **`TZ`** is your time zone, for the quiet hours, the nightly scan and the nightly backup. Without it, all times are UTC.
- **`8420:8420`**: if the port is in use already, change the first number.

A folder of a network share must be mounted on the NAS first. If it is not, Docker makes an empty folder in its place.

The file [`compose.yml`](../compose.yml) in the source is the same example with every variable in it, as comments.

Check the file:

```bash
docker compose config --quiet
```

It should print nothing. Otherwise it names the line that is wrong.

### 5. Start it

```bash
docker compose up -d
docker compose ps
```

After some seconds, `docker compose ps` should say `Up … (healthy)`. Look at the log, too:

```bash
docker compose logs
```

```
level=INFO msg=versions tapeshelf=v1.0.0-rc2 ltfs=2.4.9.0
level=WARN msg="there is no sign-in: everybody who can reach this address can do everything, also erase tapes" help="set TAPESHELF_TRUSTED_PROXY to the address of a reverse proxy that handles sign-in"
level=INFO msg=listening addr=[::]:8420
level=INFO msg="the scan has ended" result=complete problems=0 files=1204 …
```

The warning is right: do not open the port to the internet. "Sign-in through a reverse proxy" below changes that.

Now open `http://<address of the NAS>:8420` in a browser. A new installation leads to its setup, until you finish that in step 9. You should see "Let's check your tape drive", and "No tape drive found", because nothing looks for one yet. Press "Next: storage". The page lists each folder that you have put under `/storage`, with `read-only` beside it. If one is missing, go back to step 4, and run `docker compose up -d` again after the change.

### 6. Let it back up the catalog

The catalog knows what is on which tape. tapeshelf copies it every night at 04:00, in the time zone of `TZ`, to a folder that should be on another disk than `data`. Make the folder yourself: tapeshelf never does, because it would write to the wrong disk when a share is not mounted.

```bash
sudo mkdir -p /mnt/nas/backup/tapeshelf
```

Add it to the `volumes` in `compose.yml`, without `:ro`:

```yaml
      - /mnt/nas/backup/tapeshelf:/storage/backup/tapeshelf
```

Then run `docker compose up -d`, open Settings › Catalog & previews and press "Back up now". After a moment, "Last backup" has the time, and the folder has a file:

```bash
sudo ls -l /mnt/nas/backup/tapeshelf
```

```
-rw------- 1 root root 14839 … tapeshelf-catalog-3f9a1c02-20261219T030000Z.db.zst
```

**A folder for restored files.** Files come back from the tapes to `/storage/restore`, unless you choose another folder. Make one with enough room, and add it to the `volumes` too, without `:ro`. Without it, tapeshelf refuses a restore, because the files would be in the container and gone with it.

```bash
sudo mkdir -p /mnt/nas/restore
sudo chown 1000:100 /mnt/nas/restore
sudo chmod 2770 /mnt/nas/restore
```

Write the numbers of your user and your group instead of `1000:100`; `id` shows them. What comes back is as open as this folder. If it belonged to root, you could not delete what was restored. With `2770`, only you and your group get in; `2775` lets all others read.

If Docker itself runs in an unprivileged container, such as one of Proxmox, root in it is another user on the computer, often `100000`. Then the folder has to belong to that user, or tapeshelf cannot write there, and to your group: `sudo chown 100000:100 /mnt/nas/restore`, on the computer and not in the container.

```yaml
      - /mnt/nas/restore:/storage/restore
```

To restore files to where they were, their folder must be without `:ro` as long as that takes.

### 7. Connect the tape drive

tapeshelf does not touch any drive before you allow it with `TAPESHELF_DRIVE_DEVICE`. With `auto` it finds every tape drive of the NAS by itself, also one that you switch on later. These lines are needed for it. All but the last are in the example of step 4 already. The page Drive of the setup and the page Drives show the same lines.

```yaml
    volumes:
      - /dev:/dev
    device_cgroup_rules:
      - "c 9:* rmw"     # st / nst tape devices
      - "c 21:* rmw"    # sg, for LTFS and drive logs
    environment:
      TAPESHELF_DRIVE_DEVICE: auto
```

Run `docker compose up -d`, and look at the page Drive of the setup again. The drive should appear within some seconds, with its serial number. The log says why if one is left out. Without any drive, it has this line:

```
level=WARN msg="there is no tape drive; looking for one from time to time" reason="…"
```

If the variable is missing, it has this one instead:

```
level=WARN msg="tapeshelf does not look for a tape drive, because the variable that says where is not set" variable=TAPESHELF_DRIVE_DEVICE …
```

`/dev/sg3` in place of `auto` uses only this one drive. It is lost when the drive gets another name.

Test the drive before it gets your files, above all if it is a used one. "Run test" on the page Drive does it with a blank tape; step 9 says more.

### 8. Notifications, if you want them

You can set up ntfy and email in Settings › Notifications. Passwords and tokens cannot be typed in there: tapeshelf reads them from files. These are all variables about notifications. Take the lines that you need, and leave out the others.

```yaml
    environment:
      TAPESHELF_NTFY_URL: https://ntfy.sh/my-topic
      TAPESHELF_NTFY_TOKEN_FILE: /run/secrets/ntfy_token    # self-hosted ntfy with auth
      TAPESHELF_SMTP_URL: smtps://me@smtp.example.org:465
      TAPESHELF_SMTP_PASSWORD_FILE: /run/secrets/smtp_password
      TAPESHELF_MAIL_TO: you@example.org
      TAPESHELF_NOTIFY_URLS_FILE: /run/secrets/notify_urls  # gotify:// and others
      TAPESHELF_QUIET_FROM: "23:00"
      TAPESHELF_QUIET_TO: "07:00"
      TAPESHELF_WEEKLY_SUMMARY: "true"
```

A variable that ends in `_FILE` names a file in the container. Docker puts it there as a secret. For the password of your mail server, for example:

```bash
sudo mkdir -p secrets
sudo sh -c 'umask 077; cat > secrets/smtp_password'   # type it, then Enter and Ctrl+D
```

In `compose.yml`, add `secrets` to the service, on the same level as `environment`, and once more at the end of the file, without any indentation:

```yaml
services:
  tapeshelf:
    secrets: [smtp_password]

secrets:
  smtp_password:
    file: ./secrets/smtp_password
```

Run `docker compose up -d`, and press "Send a test" in Settings › Notifications. The result is shown beside it. Set `TAPESHELF_BASE_URL` too, and every message has a link to its page. [product.md](product.md#notifications), "Notifications", says what is sent and when.

### 9. Finish the setup

Open `http://<address of the NAS>:8420` again and go through the five pages. [First setup](user/first-setup.md) explains each of them:

1. **Drive.** "Run test" is optional. It needs a blank tape, writes 2 GB to it and erases it. If the tape has data, the test writes nothing and asks first; the page links to where you answer.
2. **Storage**, as in step 5.
3. **Your data.** Add collections, from the suggestions or with "New collection", where you tick the folders of one. Then press "Scan now", because a scan has to count what is in them.
4. **Plan.** The first collection goes on tape 1.
5. **First tape.** "Start writing tape 1" works as soon as a blank tape is in the drive. "Skip, I'll insert it later" works at any time, also without a drive. Both finish the setup.

After "Skip", nothing is written until you start the first tape: open `http://<address of the NAS>:8420/setup/first-tape`, or press "Add to queue" on the page Jobs. Keep the files on the NAS until the job has read the tape back, and better until there is a second copy.

## Sign-in through a reverse proxy

tapeshelf has no users and passwords. Without a reverse proxy, everybody who can reach the port can do everything, also erase tapes. A proxy asks for a password, and tells tapeshelf in a header who has signed in.

You need a reverse proxy with HTTPS, such as nginx, Traefik or Caddy, and a program for the sign-in, such as [Authelia](https://www.authelia.com), [Authentik](https://goauthentik.io) or [oauth2-proxy](https://oauth2-proxy.github.io/oauth2-proxy/). Their own pages say how to install them. The examples here are for nginx, Traefik or Caddy with Authelia, which answers at `auth.example.org`. tapeshelf gets the name `tapes.example.org`.

Authelia calls the header with the name `Remote-User`. If your program uses another one, put that into `TAPESHELF_USER_HEADER` and into the configuration of the proxy.

### 1. Give the proxy a fixed address

tapeshelf believes every name that comes from the address in `TAPESHELF_TRUSTED_PROXY`. So this must be the address of the proxy alone, and it must not change. In the `compose.yml` of the proxy:

```yaml
services:
  nginx:   # or traefik, or caddy
    networks:
      proxy:
        ipv4_address: 172.20.0.5

networks:
  proxy:
    name: proxy
    ipam:
      config:
        - subnet: 172.20.0.0/24
          ip_range: 172.20.0.128/25   # the others get an address from here
```

- Put the sign-in program into the same network, with `networks: [proxy]`.
- Without `ip_range`, another container can get the address of the proxy while the proxy is off. tapeshelf would then believe that container.
- If Docker says that the network overlaps with another one, choose other numbers, such as `10.83.0.0/24`.
- **Never name the whole network**, such as `172.20.0.0/24`. Docker passes on some connections to a published port from an address of its own in this network. We have tried it: from the NAS itself, `curl -H 'Remote-User: anybody'` was signed in as anybody. tapeshelf still starts with a network, but warns about it in the log at every start and on Settings › Access & API.

### 2. Put tapeshelf into the network

In the `compose.yml` of tapeshelf:

- Add this to the service. The page Settings › Access & API shows the same lines.

```yaml
    environment:
      TAPESHELF_TRUSTED_PROXY: 172.20.0.5    # the proxy, and nothing else
      TAPESHELF_USER_HEADER: Remote-User
      TAPESHELF_PROXY_ONLY: "true"
```

- Add `networks: [proxy]` to the service, and this at the end of the file:

```yaml
networks:
  proxy:
    external: true
```

- Delete `ports` with its line. Scripts can use the proxy too. If you keep it, a request past the proxy needs an API token, because `TAPESHELF_PROXY_ONLY` is `true`.

`/healthz` always answers `{"ok":true}`, also without a sign-in, past the proxy and with `TAPESHELF_PROXY_ONLY`, because the health check of Docker asks for it. It says nothing else.

### 3. Set up the proxy

**nginx**, 1.25.1 or newer:

```nginx
server {
    listen 443 ssl;
    http2 on;
    server_name tapes.example.org;
    ssl_certificate     /certs/tapes.crt;
    ssl_certificate_key /certs/tapes.key;

    # With the name server of Docker and these variables, nginx also starts while one of
    # the two is off, and finds it again when it has a new address.
    resolver 127.0.0.11 valid=10s;
    set $tapeshelf http://tapeshelf:8420;
    set $signin    http://authelia:9091/api/authz/auth-request;

    location / {
        auth_request      /_signin;
        auth_request_set  $user $upstream_http_remote_user;
        auth_request_set  $signin_page $upstream_http_location;
        error_page 401 =302 $signin_page;

        proxy_pass         $tapeshelf;
        proxy_http_version 1.1;
        proxy_set_header   Host $http_host;
        proxy_set_header   Remote-User $user;   # also replaces one that a visitor sends
    }

    # The frame on the page Summary gets no cookie. A secret in the address takes its place.
    location ~ ^/collections/[^/]+/summary/view/ {
        proxy_pass         $tapeshelf;
        proxy_http_version 1.1;
        proxy_set_header   Host $http_host;
        proxy_set_header   Remote-User "";
    }

    location = /_signin {
        internal;
        # A request with an API token needs no sign-in: tapeshelf checks the token.
        if ($http_authorization ~ "^Bearer ts_") { return 204; }

        proxy_pass              $signin;
        proxy_pass_request_body off;
        proxy_set_header        Content-Length "";
        proxy_set_header        X-Original-Method $request_method;
        proxy_set_header        X-Original-URL https://$http_host$request_uri;
    }
}
```

**Traefik** 3, as a file for its file provider. `https` is the name of the entry point:

```yaml
http:
  routers:
    tapeshelf:
      rule: Host(`tapes.example.org`)
      entryPoints: [https]
      middlewares: [signin]
      service: tapeshelf
      tls: {}
    # A request with an API token needs no sign-in: tapeshelf checks the token.
    tapeshelf-token:
      rule: Host(`tapes.example.org`) && HeaderRegexp(`Authorization`, `^Bearer ts_`)
      entryPoints: [https]
      middlewares: [no-user]
      service: tapeshelf
      tls: {}
    # The frame on the page Summary gets no cookie. A secret in the address takes its place.
    tapeshelf-summary:
      rule: Host(`tapes.example.org`) && PathRegexp(`^/collections/[^/]+/summary/view/`)
      entryPoints: [https]
      middlewares: [no-user]
      service: tapeshelf
      tls: {}
  middlewares:
    signin:
      forwardAuth:
        address: http://authelia:9091/api/authz/forward-auth
        authResponseHeaders: [Remote-User]   # also replaces one that a visitor sends
    no-user:
      headers:
        customRequestHeaders:
          Remote-User: ""
  services:
    tapeshelf:
      loadBalancer:
        servers:
          - url: http://tapeshelf:8420
```

**Caddy** 2, in its `Caddyfile`:

```caddy
tapes.example.org {
	# These need no sign-in, and tapeshelf checks them itself: a request with an API token, a computer
	# with a tape drive, and the frame on the page Summary, which gets no cookie and has a secret in
	# its address.
	@alone expression `header_regexp('Authorization', '^Bearer ts_') || path('/api/v1/drive-agent') || path_regexp('^/collections/[^/]+/summary/view/')`
	handle @alone {
		reverse_proxy tapeshelf:8420 {
			header_up -Remote-User
		}
	}

	route {
		request_header -Remote-User # one that a visitor sends
		forward_auth authelia:9091 {
			uri /api/authz/forward-auth
			copy_headers Remote-User
		}
		reverse_proxy tapeshelf:8420
	}
}
```

The block `route` keeps its lines in their order. Without it, Caddy would remove the name after the sign-in and not before.

### 4. Check it

Start the proxy first, then tapeshelf. Open `https://tapes.example.org/settings/access`. You should come to the sign-in page, and after the sign-in the page should say "You're signed in as" with your name.

Then see that nobody can choose a name. From another computer:

```bash
curl -i -H 'Remote-User: mallory' https://tapes.example.org/api/v1/me
```

You should get `302` and the address of the sign-in page. If you see `"user":"mallory"`, stop the proxy: it passes on what visitors send.

### A proxy that is not in the same Docker network

| The proxy runs | `ports` of tapeshelf | `TAPESHELF_TRUSTED_PROXY` |
| --- | --- | --- |
| on another computer | `"8420:8420"` | the address of that computer |
| on the NAS, without a Docker network | `"127.0.0.1:8420:8420"`, so that only the NAS itself can connect | the gateway of the network of tapeshelf |

For the second row, the gateway must not change, so give tapeshelf a network with fixed numbers. Every program on the NAS can then choose a name, because it connects from the same address as the proxy.

```yaml
services:
  tapeshelf:
    networks: [own]

networks:
  own:
    ipam:
      config:
        - subnet: 172.20.0.0/24
          gateway: 172.20.0.1
```

**If the log names a gateway of Docker, such as `172.20.0.1`, and not the proxy on the other computer,** Docker passes on the connections to the published port from its own address. Do not put the gateway into `TAPESHELF_TRUSTED_PROXY` then: everybody who reaches the port has that address, and could choose a name. Let tapeshelf use the network of the NAS directly, so that it sees who connects. In its `compose.yml`, delete `ports` and `networks` from the service, and add:

```yaml
    network_mode: host
```

tapeshelf then listens on port 8420 of the NAS. `TAPESHELF_LISTEN: ":9000"` chooses another port. The names of other containers, such as that of an exporter, do not work any more: publish their ports on `127.0.0.1`, and use that address.

If you are not sure about the address, try one. When tapeshelf refuses the proxy, the log says from where it came: `172.20.0.1 is not the trusted proxy`.

### What every proxy has to do

Open pages get their updates through one long answer, `/events`, and scripts through `/api/v1/events`.

- **Pass it on at once.** A proxy that collects an answer first holds it back for ever. tapeshelf asks for this with the header `X-Accel-Buffering: no`, which nginx follows, unless `proxy_ignore_headers` names it. In Traefik, do not use the middleware `buffering`.
- **Leave it open for at least 60 seconds without data.** tapeshelf sends something every 25 seconds. In nginx this is `proxy_read_timeout`, and its default is enough. Traefik needs nothing.
- **Use HTTP/2 to the browser**, as in the examples. With HTTP/1.1, a browser opens only six connections to one name, and each visible window with tapeshelf keeps one. More windows than that do not load.
- **Let `/collections/…/summary/view/…` pass without a sign-in.** The page Summary of a collection shows the entries in a frame that may do nothing, so the browser sends no cookie with its requests, and a sign-in page would come in place of the scripts. tapeshelf checks these addresses itself: they have a secret part that only the page Summary knows. Without this rule, the frame says "The summary is loading…" for ever, and everything else works.
- **Let `/api/v1/drive-agent` pass without a sign-in**, if you have [a drive in another computer](#a-drive-in-another-computer). That computer sends a token and cannot sign in. In the examples for Traefik and Caddy, it already passes; nginx needs [a few lines more](#3-let-the-upgrade-through-the-proxy).
- **Do not replace the header `Content-Security-Policy`** of tapeshelf, which keeps the page of an exporter in its frame. A second one beside it does no harm, if it allows scripts and frames from the same address.
- **Pass on the header `Host`.** Otherwise the buttons can be refused, because a click seems to come from another website.

Compression does no harm: nginx with `gzip` and Traefik with `compress` pass on each update at once.

**When the sign-in expires**, a page that is open goes on getting updates, because the proxy checks the sign-in only when the stream begins. With the next button, the page notices it: the button does nothing, and the page says that it may be out of date. The same happens when the stream ends, for example after a restart of tapeshelf or when you come back to a hidden tab. The page keeps its content, and goes on by itself when you have signed in again in any tab.

### If you have locked yourself out

Variables win over everything that was set in the user interface. Set `TAPESHELF_PROXY_ONLY: "false"` in `compose.yml`, keep `ports`, run `docker compose up -d`, and open tapeshelf at the address of the NAS. Put it back to `"true"` when the proxy works.

## Tokens for scripts

A script uses the API with a token. Create one in Settings › Access & API. tapeshelf shows the secret once. Send it with every request:

```bash
curl -H "Authorization: Bearer $TOKEN" http://nas:8420/api/v1/me
```

You should see the name of the token and its scopes. [api.md](api.md) describes the API.

Each scope includes those above it. Give a script the smallest one that is enough.

| Scope | What a program with this token can do |
| --- | --- |
| `read` | see everything except the tokens: also the names of all your files, but of the address of your ntfy topic only the server |
| `queue` | also start scans and jobs, eject tapes and answer problems |
| `manage` | also change collections, places, trips, labels and the plan, and **run commands in the container**; see below |
| `admin` | everything: also change the settings and the sign-in, create tokens, recover the catalog and test a drive |

**`manage` can run commands.** A snapshot collection can have a command that runs before each snapshot, its `pre_command`, for example to dump a database. Whoever may change collections may set it. Whoever has `queue` can make it run by starting a snapshot, but cannot change it. The command runs as root in the container, with everything that the next section lists. So give `manage` only to programs that you would also let run commands on the NAS.

- The line goes to `/bin/sh` in the folder `/`. It gets `PATH`, `HOME`, `LANG` and `TZ`, and none of the variables of tapeshelf. Only programs that are in the container can run: to dump a database of another container, reach it through the network or let that container do it.
- After an hour, the command is killed with everything that it has started. What it leaves in the background is killed as soon as it ends.
- The last lines of its output go into the log of the job, which everybody with `read` can see. The command itself can be seen with `read` too, in the settings of the collection. So let it read a password from a file. Neither of them is ever on a tape.

A token works without the sign-in of the proxy, from everywhere. Revoke it in the same place.

## A drive in another computer

The tape drive does not have to be in the NAS. A computer that is on only for backups can have it, and run the same image with the command `tapeshelf drive-agent`. That program connects to tapeshelf, opens no port and keeps no catalog. Its drive is on the page Drives like one in the NAS, and the jobs use it while the computer is on. [drive-agent.md](drive-agent.md) has the design.

### 1. Make a token

You can do this before the setup is finished: its first page, under "The drive is in another computer", has a button that leads to the tokens, and the page with the tokens has one that leads back. In Settings › Access & API, press "New token", choose "Connect a tape drive" and create it, one for each such computer. Whoever has this token can act as a drive and gets the files that jobs write to it, so keep it as safe as your files. It can do nothing else. A script makes one with the scope `drive`; [Scripts and the API](user/scripts.md#a-token-for-a-tape-drive) has the command. Put its secret into a file next to `compose.agent.yml` on that computer:

```bash
sudo mkdir -p secrets
sudo sh -c 'umask 077; cat > secrets/drive_token'   # paste the token, then Enter and Ctrl+D
```

The file has to belong to root, and with these commands it does. The agent runs as root in its container, but without the right to read the files of other users: it needs no file of yours. With a token that belongs to you, it stops with "names a file that cannot be read: permission denied" and starts again for ever. `sudo chown root:root secrets/drive_token` puts that right.

### 2. Write compose.agent.yml

Docker gets the image by itself when you start the agent. Use the same version as in the `compose.yml` of the NAS; if you have [built the image](#2-get-the-image) there, build it from the same source here, with the same two lines. If one side is so much newer that they do not understand each other, the connection is refused, and the page Drives says which side is older. The card of the computer there shows both versions next to each other. Copy `compose.agent.yml` from the repository and change three things:

- `TAPESHELF_AGENT_SERVER` is the address of tapeshelf, as in the browser. `http://` with the address of the NAS works too, without a proxy, but then everybody in your network can read the token and the files; the agent says so in its log, and the page Drives does on the card of the computer.
- `hostname` is the name that the page Drives, Jobs and the messages show for the computer.
- The volume `/spool` should be on a fast disk with room for `TAPESHELF_AGENT_SPOOL_GB`, 200 GB by default. Files wait there until the tape can run without stopping. The page Drives shows how fast that disk is, which part of the way to the tape is the slowest, and whether a larger spool would help.

Keep `stop_grace_period: 10m`: when the computer shuts down, LTFS still writes the index to the tape.

**Switch off automatic sleep**, at least while jobs run. A computer that sleeps ends the connection, also in the middle of a tape. While the computer is off, jobs that need its drive wait. Everything else works. Overview and Jobs say "1 job waits. Switch on the computer with the drive.", with about how long the jobs take, and after ten minutes a message says the same, by the rule "A tape needs changing" in Settings › Notifications.

Start it with `docker compose -f compose.agent.yml up -d`. Within a few seconds, the page Drives shows the computer and its drive, and so does the first page of the setup. If it is the only drive that tapeshelf has ever seen, it gets all jobs by itself. Otherwise it is new and gets no jobs until you give it a role there.

### 3. Let the upgrade through the proxy

The agent asks for `/api/v1/drive-agent` with the headers `Connection: Upgrade` and `Upgrade: tapeshelf-drive/1`, as a WebSocket does, and the connection then lasts as long as both are on. A proxy has to pass both headers on. Traefik and Caddy do that by themselves. nginx needs a `map` in the block `http`:

```nginx
map $http_upgrade $connection_upgrade {
    default upgrade;
    ''      close;
}
```

and this location next to the others of tapeshelf. The request has a token, so it needs no sign-in:

```nginx
    location = /api/v1/drive-agent {
        proxy_pass         $tapeshelf;
        proxy_http_version 1.1;
        proxy_set_header   Host $http_host;
        proxy_set_header   Remote-User "";
        proxy_set_header   X-Forwarded-For $remote_addr;
        proxy_set_header   Upgrade $http_upgrade;
        proxy_set_header   Connection $connection_upgrade;
    }
```

`X-Forwarded-For` is only for a computer that you have to recognise before you accept it: the page then shows its address, as the proxy says it. Without this line, nginx passes on what the computer itself has sent.

Without the two headers, tapeshelf answers `426`. The page Drives then says under "A computer was refused" that the proxy has to pass on the headers `Upgrade` and `Connection`, and so does the log of the agent. Both sides send a ping when nothing has come for 15 seconds, so the 60 seconds of `proxy_read_timeout` are enough.

### 4. Let tapeshelf switch the computer off

You can skip this. Without it, tapeshelf never switches the computer off, and nothing in tapeshelf can change that: only the files on the computer with the drive can.

The container gets no power over the computer. It writes a request into a folder, and systemd, which runs on the computer itself, sees the request and shuts the computer down in the usual way. This needs a Linux with systemd, such as Debian. As root, in the folder with the files of tapeshelf:

```bash
mkdir -p /srv/tapeshelf/poweroff && chmod 700 /srv/tapeshelf/poweroff
cp systemd/tapeshelf-poweroff.path systemd/tapeshelf-poweroff.service /etc/systemd/system/
systemctl daemon-reload
systemctl enable --now tapeshelf-poweroff.path
```

Then take the `#` away in `compose.agent.yml` from the volume with `/srv/tapeshelf/poweroff` and from `TAPESHELF_AGENT_POWEROFF_DIR`, and run `docker compose -f compose.agent.yml up -d`. The log of the agent says "tapeshelf may switch this computer off when nothing uses its drives", or why it cannot. For another folder, change it in `compose.agent.yml` and in both files of systemd.

On **Drives**, the card of the computer now has the button **Switch off**, and the choice **Switch off when nothing has needed it for**. [A drive in another computer](user/another-computer.md#let-it-switch-itself-off) says when it goes off by itself.

- **The computer decides itself whether it is safe**, whatever tapeshelf asks for. It stays on while a tape is mounted, loaded, ejected, formatted, erased, checked or tested, while a drive is cleaned or measures a new tape, and while files wait in the spool that are not on a tape.
- **A request is used once.** It is deleted before the computer goes off, and one that is older than five minutes, or that is there when the computer starts, does nothing.
- **If the computer is still on after five minutes**, the drive works again as before, and the log of the agent says what went wrong. Usually `tapeshelf-poweroff.path` does not run, or watches another folder: `systemctl status tapeshelf-poweroff.path`.
- Whoever can write into that folder can switch the computer off, and nothing else. So only root may write there.

## A server without a drive of its own

If the only drive is in another computer, the container of tapeshelf needs no access to tapes. You can delete these lines from the service in its `compose.yml`:

| Delete | It is for |
| --- | --- |
| `- /dev:/dev` under `volumes` | finding a tape drive |
| `device_cgroup_rules` with both rules | opening one |
| `devices` with `/dev/fuse` | mounting a tape |
| `SYS_ADMIN` in `cap_add` | the same. Keep `DAC_OVERRIDE`, `CHOWN` and `FOWNER`, which are for your files |
| `security_opt` with `apparmor:unconfined` | the same |

Do not set `TAPESHELF_DRIVE_DEVICE`. The log then says at each start that tapeshelf does not look for a tape drive, which is right here. This also closes the gap that the next section describes. If a drive comes into this computer later, put the lines back, and go on with [step 7](#7-connect-the-tape-drive).

## What the container may do

The container runs as root, with fewer rights than root on the NAS. Still, treat it as a part of the NAS: whoever can run commands in it can do much harm.

| It may | Why |
| --- | --- |
| mount file systems (`SYS_ADMIN`, and no AppArmor profile) | a tape is mounted with LTFS |
| read every file in the folders that you give it, whoever owns it (`DAC_OVERRIDE`) | to archive them. `:ro` keeps tapeshelf from changing them, but not somebody who runs commands in the container, because mounting is allowed |
| give files another owner and other permissions (`CHOWN`, `FOWNER`) | restored files get theirs back |
| open all tape drives and **all SCSI generic devices**, `/dev/sg*` | LTFS reaches the drive through such a device. Every SATA, SAS and USB disk of the NAS has one too, and through it a program can read and write the whole disk |

Docker cannot tell the `sg` device of a drive from that of a disk: the rule `c 21:* rmw` is for all of them. **It is only tapeshelf itself that leaves the disks alone.** It opens a device only if the kernel says at that moment that it is a tape drive. The rules do keep the container from the disks under their normal names, such as `/dev/sda`.

To close this gap, give the container one drive instead of all: delete `/dev:/dev` and both lines under `device_cgroup_rules`, add `/dev/sg3:/dev/sg3` under `devices`, and set `TAPESHELF_DRIVE_DEVICE: /dev/sg3`. Then you have to change the file whenever the drive gets another name, which can happen at every start of the NAS. Check it each time: the name can belong to a disk then. Docker does not start the container while the device is missing.

## All variables

None of them is needed. Put them under `environment` in `compose.yml`, and run `docker compose up -d`. A value from here wins over the one in the user interface, which shows it as locked.

| Variable | Default | Meaning |
| --- | --- | --- |
| `TZ` | UTC | your time zone, such as `Europe/Berlin`: for the nightly scan and backup, the quiet hours and all times that tapeshelf shows |
| `TAPESHELF_NTFY_URL` | none | ntfy topic, e.g. `https://ntfy.example.org/ts-7f3a`; without a user, a password or parameters |
| `TAPESHELF_NTFY_TOKEN_FILE` | none | file with the access token of an ntfy server that needs one |
| `TAPESHELF_SMTP_URL` | none | mail server, e.g. `smtps://me@smtp.example.org:465`; without a password |
| `TAPESHELF_SMTP_PASSWORD_FILE` | none | file with the SMTP password |
| `TAPESHELF_MAIL_TO` | none | one email address |
| `TAPESHELF_NOTIFY_URLS` | none | extra shoutrrr URLs, separated by commas. They get every event that has a tick for the phone or for email |
| `TAPESHELF_NOTIFY_URLS_FILE` | none | file with the extra shoutrrr URLs, for those that contain a token; not together with `TAPESHELF_NOTIFY_URLS` |
| `TAPESHELF_QUIET_FROM` | `23:00` | when the quiet hours begin. Problems are sent anyway, and everything else waits for their end |
| `TAPESHELF_QUIET_TO` | `07:00` | when they end. The same time twice means no quiet hours |
| `TAPESHELF_WEEKLY_SUMMARY` | `true` | send the weekly summary, on Monday at the end of the quiet hours |
| `TAPESHELF_TRUSTED_PROXY` | none | address of the reverse proxy alone, e.g. `172.20.0.5`. Everything that connects from there may name any user; see "Sign-in through a reverse proxy". A network such as `172.20.0.0/24` works too, but the log and Settings › Access & API warn about it, because every address in it may name any user |
| `TAPESHELF_USER_HEADER` | `Remote-User` | header in which the proxy names the user |
| `TAPESHELF_PROXY_ONLY` | `true` | refuse requests that bypass the proxy and have no token, except for `/healthz`. The default has no effect without a trusted proxy; setting it to `true` without one stops start-up |
| `TAPESHELF_TAPE_PREFIX` | `T` | start of tape numbers: 1 or 2 capital letters |
| `TAPESHELF_TAPE_DIGITS` | `3` | digits in tape numbers: 3 or 4 |
| `TAPESHELF_COPY_SCHEME` | `plus_100` | numbers of copies: `plus_100` or `next_free` |
| `TAPESHELF_BACKUP_DIR` | `/storage/backup/tapeshelf` | folder for the nightly catalog backup, which must exist and be writable; the default is inside `TAPESHELF_STORAGE_DIR`. It must be apart from `TAPESHELF_DATA_DIR` and `TAPESHELF_STAGING_DIR`, or tapeshelf does not start |
| `TAPESHELF_BACKUP_KEEP` | `30` | how many catalog backups to keep, up to 365 |
| `TAPESHELF_KEEP_OWNER` | `true` | keep owner and permissions in the catalog and on tapes |
| `TAPESHELF_KEEP_MIME` | `true` | keep the type from contents in the catalog |
| `TAPESHELF_KEEP_XATTRS` | `false` | keep extended attributes (`user.*`) in the catalog and on tapes |
| `TAPESHELF_CHECK_EVERY_MONTHS` | `12` | how often every tape is read back, up to 120 months |
| `TAPESHELF_SCAN_AT` | `03:00` | when the storage folder is scanned every day, in the time zone of the variable `TZ`; `off` means only with "Scan now", and once more at the start if a restart has interrupted a scan. The catalog is backed up at 04:00, so choose another time |
| `TAPESHELF_EJECT_AFTER_MINUTES` | `0` | after how many minutes tapeshelf ejects a tape that no job needs, 5 to 1440; `0` means never. See "Tape drives" in [product.md](product.md#tape-drives) |
| `TAPESHELF_POWEROFF_AFTER_MINUTES` | `0` | after how many minutes in which nothing needs it tapeshelf switches off a computer with tape drives, 10 to 1440; `0` means never. It is only for a computer whose drive agent allows it; see "Let tapeshelf switch the computer off" above |
| `TAPESHELF_BUFFER_MB` | `2000` | memory for data that waits for a tape, in MB for each drive, 64 to 64000. It is taken only while tapeshelf writes. With less free memory, half of what is free is used |
| `TAPESHELF_STAGE_BELOW_MB_S` | `-1` | sources that read more slowly than this, in MB/s, go through a buffer in the staging folder; `0` switches that off. `-1` takes the lowest speed at which a drive can write the tape: 47 for LTO-5, 54 for LTO-6, 102 for LTO-7, 112 for LTO-8, 177 for LTO-9 and 162 for LTO-10 |
| `TAPESHELF_STAGING_GB` | `100` | how large the buffer for slow sources in the staging folder may get, in GB, 1 to 20000. It is filled before the tape starts, and again while the tape runs. The tape stops when the buffer is empty. If the disk has less room, the buffer is smaller, and 1 GB always stays free |
| `TAPESHELF_STAGE_ALWAYS` | none | folders whose files go through the staging folder whatever their speed is, separated by commas, as `/storage/movies,/storage/nas2`. It is for a source that is fast enough on average, but stops now and then |
| `TAPESHELF_SYNC_EVERY_GB` | `10` | after how much the tape gets an index with what was written, in GB, up to 1000. An interruption costs at most that much, as long as the drive keeps its power. If the drive loses its power while it writes, everything that the job has written is written again; see [After a power cut](user/troubleshooting.md#after-a-power-cut). A whole tape always gets between 20 and 100 of them, so it is never less than 14 GB on LTO-5 and 175 GB on LTO-9 |
| `TAPESHELF_SPOOL_START` | `in_time` | when the tape starts in a drive on another computer, which collects the files on a disk of its own first: `in_time` as soon as the rest will come in time, so that the tape does not have to stop, or `complete` when everything is there. If that disk is full, the tape starts in any case |
| `TAPESHELF_DATA_DIR` | `/data` | the catalog and the previews; the directory must exist |
| `TAPESHELF_STORAGE_DIR` | `/storage` | root of everything that can be archived |
| `TAPESHELF_STAGING_DIR` | `/staging` | room to copy tapes and slow sources |
| `TAPESHELF_PREVIEW_WORKERS` | `2` | how many previews of photos and pictures of summaries are made at the same time, 1 to 16. Without it, there are 2 previews of photos, and together with the pictures of summaries one for each processor, 8 at most; see "Photos and previews" in [product.md](product.md) |
| `TAPESHELF_LISTEN` | `:8420` | address of the web server |
| `TAPESHELF_BASE_URL` | none | address under which you open tapeshelf, for the QR codes on labels and the links in notifications, e.g. `https://tapes.example.org` |
| `TAPESHELF_HOSTS` | none | names under which tapeshelf is opened without sign-in, separated by commas, e.g. `nas.example.org`. IP addresses, names without a dot and private endings such as `.lan` and `.local` always work |
| `TAPESHELF_DRIVE_DEVICE` | none | `auto` for every tape drive of the computer, or one drive, as a SCSI generic device such as `/dev/sg1` or a link to it; see step 7. Without it, no real drive is touched. Not used together with `TAPESHELF_DEV` or `TAPESHELF_DEMO` |
| `TAPESHELF_DEV` | `false` | pages and tools for developers, with a simulated drive |
| `TAPESHELF_DEV_DRIVE_DIR` | `/data/dev-drive` | the simulated drive and its tapes; the default is inside `TAPESHELF_DATA_DIR`. Without `TAPESHELF_DEV` nothing reads it |
| `TAPESHELF_DEV_DRIVE_GENERATION` | `5` | the generation of the simulated drive, 5 to 10. Without `TAPESHELF_DEV` nothing reads it |
| `TAPESHELF_AGENT_SERVER` | none | only for `tapeshelf drive-agent` on another computer with a tape drive: the address of tapeshelf, such as `https://tapes.example.org`. tapeshelf itself does not start with it; see "A drive in another computer" above |
| `TAPESHELF_AGENT_TOKEN_FILE` | none | only for the drive agent: a file with a token that has the scope `drive` |
| `TAPESHELF_AGENT_SPOOL_DIR` | `/spool` | only for the drive agent: the folder for the spool of its drives |
| `TAPESHELF_AGENT_SPOOL_GB` | `200` | only for the drive agent: how large the spool of a drive can become. 1 GB of the disk always stays free |
| `TAPESHELF_AGENT_POWEROFF_DIR` | none | only for the drive agent: a folder of its computer into which it writes a request to switch the computer off. Without it, tapeshelf cannot do that; see "Let tapeshelf switch the computer off" above |
| `TAPESHELF_DEMO` | `false` | serves sample data in place of everything that is real; see "Demo mode" in [product.md](product.md#demo-mode) |
| `TAPESHELF_DEMO_TRAFFIC_DIR` | none | only for the public demo on the internet: a folder for the count of what it has sent this month. Demo mode then closes after 100 GB until the month ends; see [public-demo.md](public-demo.md). Without it, there is no such limit and no file |
| `TAPESHELF_DEMO_ADDRESS_HEADER` | none | only for the public demo on the internet: the header in which the proxy in front of it names the address of a visitor, such as `Fly-Client-IP`. Demo mode then has a limit for each address; see [public-demo.md](public-demo.md#one-address). Set it only if the proxy always writes this header itself. Without it, there is no such limit |
| `SSL_CERT_DIR` | none | folder in the container with the certificate of your own authority, as a PEM file, if your mail or ntfy server has one. The public authorities still work |

- An empty variable counts as unset. Write numbers, times and `true` in quotation marks, such as `"30"`.
- tapeshelf does not start with a `TAPESHELF_*` variable that it does not know, or with a wrong value. The log lists every problem, and never shows a value.
- tapeshelf does not start either when `TAPESHELF_DATA_DIR` or `TAPESHELF_STAGING_DIR` is the folder of `TAPESHELF_STORAGE_DIR`, lies inside it, or has it or a part of it inside. Links count, and so do two paths of the container to the same folder of a disk or share.
- Leave `TAPESHELF_DATA_DIR`, `TAPESHELF_STORAGE_DIR`, `TAPESHELF_STAGING_DIR` and `TAPESHELF_LISTEN` alone in the container. Change the left side of `volumes` and `ports` instead. Only with `network_mode: host`, `TAPESHELF_LISTEN` is the way to another port.

## Where your data is

| What | Where | If it is lost |
| --- | --- | --- |
| the catalog, with the settings, the collections and the history | `catalog.db` in `/srv/tapeshelf/data`. While tapeshelf runs, `catalog.db-wal` and `catalog.db-shm` belong to it | restore a backup, or read the tapes, see below |
| what exporters have sent besides their texts | the folder `summaries` there, and the small pictures in `previews.db` | press "Update now" in the settings of the collection. What only a tape still has loses its picture |
| what a drive needs while it is in use | the folder `ltfs` there | nothing |
| the backups of the catalog | the folder of step 6, 30 files | the next night makes a new one |
| copies of tapes that are under way | `/srv/tapeshelf/staging` | a copy that is under way reads its tape again |
| `compose.yml` and `secrets` | `/srv/tapeshelf` | write them again, so keep a copy |
| your files | where they were. tapeshelf reads them only | |

Never copy `catalog.db` while tapeshelf runs: the copy can be damaged. Use the backups, or stop tapeshelf first.

## Restore the catalog from a backup

You need this when the disk with `data` is broken, when tapeshelf says that the database is damaged, or to move to another NAS. On a new NAS, do steps 1 to 4 and step 6 first, without starting tapeshelf.

**What you lose:** everything since the backup. tapeshelf makes one every night, and one after each tape that it has finished. If a tape was written later, the catalog does not know it, and would give its number to the next tape. So do step 5 before anything else is written.

1. Choose the backup. The time in its name is in UTC. The part before it, such as `3f9a1c02`, is the number of the installation. If there are several, some backups are from another tapeshelf, or from one that was started with an empty `data`.

   ```bash
   sudo ls /mnt/nas/backup/tapeshelf
   ```

2. Stop tapeshelf, and move the old catalog away. All three files have to go: with an old `catalog.db-wal` beside it, the restored catalog would be damaged.

   ```bash
   cd /srv/tapeshelf
   docker compose down
   sudo mkdir data/old
   sudo sh -c 'mv data/catalog.db* data/old/'
   ```

   If there is no old catalog, the last command says so. That is fine.

3. Unpack the backup. `zstd` is a package of every Linux. If your NAS does not have it, unpack the file on another computer, and copy the result to the NAS.

   ```bash
   sudo zstd -d /mnt/nas/backup/tapeshelf/tapeshelf-catalog-3f9a1c02-20261219T030000Z.db.zst \
     -o data/catalog.db
   ```

   It says how many bytes it has written.

4. Start tapeshelf, and look at the log:

   ```bash
   docker compose up -d
   docker compose logs
   ```

   It should say `listening`, and Collections should show your collections.

5. If a tape was written after the backup, insert it, open `http://<your NAS>:8420/recovery` and press "Read this tape". Nothing is written to the tape. Do this for each such tape, also for one that the catalog knows already, before tapeshelf writes anything new: a job that waits for a blank tape has chosen its number, which can be the one of your tape. The page says so then; cancel that job first.

   The page says what is new in the catalog. A script can do the same with `POST /api/v1/recovery/read-tape`; see [api.md](api.md#catalog-and-recovery), "Catalog and recovery". If the page says that the files were not added, see [A tape that is not added](#a-tape-that-is-not-added).

6. Create new API tokens. They are not in a backup, so that one that you have revoked does not come back. A computer with a tape drive needs no new one: open the page Drives and press "Accept this computer", as in the next section.

7. When everything is right, delete the old files: `sudo rm -r data/old`.

## Recover the catalog without a backup

Every tape has a copy of the catalog from when it was written. Start tapeshelf with an empty `data`, and insert the tape that you wrote last. Open tapeshelf: it finds the tape within a minute, and leads you to the page Recovery. It only reads tapes.

If the drive is in another computer, that one goes on to connect with the token that it has, which the empty catalog does not know. The first page of the setup shows it within about a minute, under its name and with a code. Compare the code with the one in the log on that computer, `docker compose -f compose.agent.yml logs --tail 20`, and press "Accept this computer". It connects by itself, which can take another minute, and the tape in its drive is found then. You can also create a new token as before.

[product.md](product.md#recovering-the-catalog), "Recovering the catalog", says what comes back and what does not.

When no tape is asked for any more, tapeshelf compares the catalog with the files in `/storage`. It opens none that has the known size and time. The last step on the page lists what does not come back from a tape, with links: the addresses for notifications, the commands before a snapshot, the sign-in if there is none, and the API tokens. Then press Finish. Nothing is written to a tape by itself before that. You do not have to wait for the comparison.

On the page Jobs, the job that wrote the tape is done if it had nothing left to write, and its log says that the catalog comes from its copy. To be certain of the tape, add a check of it to the queue later: the button is on the page of the tape. Jobs that were not finished when that copy was made are cancelled. What they were to write waits again.

Mount your folders at the same paths in `/storage` as before. If the NAS was lost too, that is no problem: press Finish with an empty `/storage`, and bring the files back with Find and restore. tapeshelf does not take them for deleted.

For a catalog with a million files, see [product.md](product.md#recovering-the-catalog), "Recovering the catalog", for the room in `data`. A script can do the same: [api.md](api.md#catalog-and-recovery), "Catalog and recovery".

### A tape that is not added

A tape can end with a warning that its files were not added. The job on the page Jobs says why, and so does the page `/recovery` while the tape is in the drive. Nothing was written to the tape. Do not erase it.

| What the job says | What it means | What you can do |
| --- | --- | --- |
| The number belongs to another tape here | The catalog came back from an old backup or an old tape, which did not know this one, so a new tape got its number. The job names that tape | Read the files without tapeshelf |
| A job keeps the number for a new tape | The job waits for a blank tape and has chosen the number of this one | Cancel the job, read the tape again, and then start the job again |
| It belongs to another tapeshelf, or to a catalog that was lost | The catalog on it has nothing in common with the one here | If it is not yours, nothing. If it is, read the files without tapeshelf |
| Nothing says whether it belongs to this library, because its copy of the catalog cannot be read | It has only the list of its own files, and that does not say where it belongs | If you have not pressed Finish yet, read a tape first that was written after it, and then this one again. After that, read the files without tapeshelf |
| Nothing says whether it belongs to this library, and to read another tape first | It was written before every tape that the catalog here knows, and neither knows the other | Read a tape that was written later: its catalog knows both. Then read this one again |

[Reading a tape without tapeshelf](user/without-tapeshelf.md) has the steps, and `/_tapeshelf/README.txt` on the tape has them for this very tape. Put the files into a folder of a collection: then they go on a tape that the catalog knows. Keep the old one until that is done.

So that no number is given twice, read all tapes before anything new is written, also those that were written after the backup.

## Upgrade, and go back

A new version changes the database when it starts for the first time. It does all of it or nothing, so a start that is interrupted does no harm. An older version does not open the database afterwards. From version 1.0.0 on, an upgrade keeps everything in the database. Still, make a copy first:

```bash
cd /srv/tapeshelf
docker compose down
sudo cp data/catalog.db data/catalog-before.db
```

`docker compose down` must not leave a `data/catalog.db-wal` behind. If it does, tapeshelf was killed: start it once more, and stop it again.

The [changelog](../CHANGELOG.md) has all versions, and what each one asks of you. Write the new version into the line `image:` of `compose.yml`, and remember the old one. Then start tapeshelf; Docker downloads the image first:

```bash
docker compose up -d
docker compose logs
```

The log should have the new version and `listening`. If tapeshelf does not start, the log says why, and the database is as it was.

If the drive is in another computer, write the same version into its `compose.agent.yml`, and run `docker compose -f compose.agent.yml up -d` there.

**To go back**, write the old version into `compose.yml` again, and take the copy:

```bash
docker compose down
sudo rm -f data/catalog.db data/catalog.db-wal data/catalog.db-shm
sudo cp data/catalog-before.db data/catalog.db
docker compose up -d
```

What has happened since the upgrade is lost, as with a backup. If you only change the version, tapeshelf does not start, and says `the database was written by a newer version of tapeshelf`.

Delete the copy and the old image when you are content with the new version. `docker image ls` shows the images with their versions:

```bash
sudo rm data/catalog-before.db
docker image rm ghcr.io/tapeshelf-org/tapeshelf:<old version>
```

**If you have built the image until now**, your `compose.yml` has the lines `image: tapeshelf/tapeshelf` and `pull_policy: never`. For the published image, put the one line `image:` of [step 4](#4-write-composeyml) in place of both. To go back, write the two lines again: your own image is still there. If you had built it from a newer source than that of the version, tapeshelf may refuse the database as above.

**If you go on building it**, keep the old image before you build the new one, with `docker tag tapeshelf/tapeshelf tapeshelf/tapeshelf:before`. To go back, run `docker tag tapeshelf/tapeshelf:before tapeshelf/tapeshelf` in place of the change in `compose.yml`.

## Stop tapeshelf

```bash
docker compose down
```

This keeps all data. When a tape is in use, it can take minutes, because LTFS still writes the index to the tape. The log says then "waiting until LTFS has finished with the tape". tapeshelf waits 9 minutes for that at most, and `stop_grace_period` gives it 10 minutes for everything. With less, as with the 10 seconds that Docker gives by default, nothing that was archived is lost, but the next start can take minutes longer, because LTFS checks the whole tape first. Do not use `docker kill`, and do not switch off the NAS before it has ended. A normal stop ends with exit code 0. An open page or download does not delay it. A request that is still running after 5 seconds is cut off, with the warning "requests took too long and were cut off" in the log; nothing that was saved is lost.

**If it hangs because a network share is gone:** a program that is waiting for a share cannot be stopped by anybody, until the share answers again. Bring the server of the share back. If that is not possible, let the NAS give up the share with `sudo umount -f -l /mnt/nas/photos`, and stop tapeshelf again.

A share that was mounted on the NAS after tapeshelf had started is not in the container. Run `docker compose restart`. To do without it, give the container the folder above the shares, such as `/mnt/nas:/storage:ro,rslave`.

To remove everything, run `docker compose down --rmi all`, which also deletes the images that `compose.yml` names, and delete `/srv/tapeshelf`. Tapes stay readable without tapeshelf: [tape-format.md](tape-format.md) says how.

## If something does not work

| What you see | What to do |
| --- | --- |
| `failed to resolve reference` or `manifest unknown` | There is no such version, or the NAS does not reach `ghcr.io`. Compare the line `image:` with step 4. There is no `latest`. |
| `No such image` | `compose.yml` has `pull_policy: never`, which is only for an image that you build. Build it as in step 2, or delete this line and take the line `image:` of step 4. |
| `exec format error` | The computer has no x86-64 processor. See step 2. |
| the container starts again and again | `docker compose logs --tail 20` says why. Most often it is a wrong variable. |
| `TAPESHELF_… is not a variable that tapeshelf knows` | It is misspelt, or from another version. "All variables" has the right names. |
| `the data directory must be on a local disk` | `data` is on a network share. Move it. |
| `address already in use` or `port is already allocated` | Another program has the port. Change the first number of `8420:8420`. |
| `tapeshelf does not know the name "nas.example.org"` | Without sign-in, tapeshelf opens only under its IP address and under names that no website can have. Add the name to `TAPESHELF_HOSTS`. |
| `Sign in through the reverse proxy, or send an API token` | You are past the proxy, or the proxy has another address than `TAPESHELF_TRUSTED_PROXY`. The log has the address. |
| `the trusted proxy is a whole network` in the log | `TAPESHELF_TRUSTED_PROXY` names a network, and everything in it may name any user. Give the proxy a fixed address and name that alone; see "1. Give the proxy a fixed address". |
| `The reverse proxy did not say who is signed in` | The proxy does not send `Remote-User`, or sends another header. `TAPESHELF_USER_HEADER` names it. |
| `The token of the computer with the drive is missing or wrong` | The request for `/api/v1/drive-agent` came without a token of tapeshelf. Look at the file with the token on that computer: it begins with `ts_`. If that is right, a proxy removes the header `Authorization`. |
| the page says that it may be out of date, and a reload does not help | The proxy holds back `/events`. See "What every proxy has to do". |
| a summary is "loading" for ever | The proxy asks the frame for a sign-in, or replaces the header `Content-Security-Policy`. See "What every proxy has to do". |
| no drive is found | Is `TAPESHELF_DRIVE_DEVICE: auto` there? The log then says what is wrong with each drive. Does step 1 show the drive on the NAS? |
| "Cannot be used" next to a drive | The page says why: it is older than LTO-5, or LTFS has no support for it. No setting changes that. |
| "Calibrating a new tape" | That is normal with a new LTO-9 tape, once, and can take up to two hours. Leave the tape in and the drive on, or it begins again. You may stop and start tapeshelf meanwhile. |
| `add "c 21:* rmw" to device_cgroup_rules` | The container may not open the drive. Compare your file with step 7. If the lines are there, the module `sg` was loaded after the container had started, and Docker has left out the rule: load the module at every start of the NAS as in step 1, and restart the container once. |
