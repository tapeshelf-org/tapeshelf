# Scripts and the API

A script can do everything that the buttons of tapeshelf do. This page is for you if you want to start a scan after your nightly download, queue a job from the command line, or see the state of your tapes in Home Assistant. You need `curl` or any language that can send HTTP requests.

> [!WARNING]
> tapeshelf has never used a real tape drive. Until the runs in [hardware-runs.md](../hardware-runs.md) are done, do not let a script delete files because tapeshelf has them on a tape.

The picture shows tapeshelf with made-up data, the household of its demo mode.

## Make a token

A token is the password of one script. Make one for each, so that you can end one without the others.

1. Open **Settings › Access & API**, and press **New token**.
2. Type a **Name**, such as `nas-cron`. The jobs that the script adds have this name.
3. Under **What it can do**, choose the smallest scope that is enough; see the table below. For the examples on this page, that is **Queue jobs**.
4. Press **Create the token**. You should see a text that begins with `ts_`. Copy it now: tapeshelf shows it only once.
5. Press **I have copied it**. The token is in the list, with what it can do and when it was last used.

![Settings, Access & API, with two tokens in the list and an example below](screenshots/30-SettingsAccess.png)

Keep the token in a file that only the user of the script can read, and not in the script. If somebody else has seen it, press **Revoke**. It stops working at once.

### What a token can do

Each scope includes those above it.

| On the page | Scope | For example |
| --- | --- | --- |
| **Read status** | `read` | a widget that shows how much is on tape. It also sees the names of all your files |
| **Queue jobs** | `queue` | start a scan or a job, eject a tape, answer a problem, also with ERASE |
| **Manage collections and tapes** | `manage` | make a collection, move a tape to another place. It can also run commands in the container; [Install](../install.md#tokens-for-scripts) says why |
| **Everything** | `admin` | change the settings, make other tokens |

**Connect a tape drive** is the scope `drive`. It stands alone: no other scope includes it, not even **Everything**, and it includes none. It is no scope for a script, but for [a computer with a tape drive](another-computer.md). Whoever has such a token gets the files that jobs write to that drive.

## Try it

Put the address of your NAS and the token into two variables:

```sh
NAS=http://nas:8420
TOKEN=ts_...
curl -H "Authorization: Bearer $TOKEN" "$NAS/api/v1/me"
```

You should see the name of the token and its scopes:

```json
{"user":"nas-cron","via":"token","scopes":["read","queue"]}
```

If you see `unauthorized`, the token is wrong or was revoked. If you see a page of your sign-in, the proxy has stopped the request: let requests with a token through, as [Install](../install.md#3-set-up-the-proxy) shows, or use the address of the NAS itself.

## Start a scan

tapeshelf looks for new files once a day. After a download or a copy, a script can ask for it at once:

```sh
curl -H "Authorization: Bearer $TOKEN" -X POST "$NAS/api/v1/scan"
```

You should see `"state":"walking"`. The scan goes on by itself. If one runs already, this starts nothing twice. `GET /api/v1/scan` says later how it ended and what was new.

## Queue a job

This writes what waits in the collection `films`, also if it is too little for a tape to begin by itself. The name in the address is the `id` of the collection, which you also see in the address of its page in the browser.

The first request only asks what would happen. The second one adds the job.

```sh
curl -H "Authorization: Bearer $TOKEN" -d '{"force": true}' "$NAS/api/v1/collections/films/archive?dry_run=true"
curl -H "Authorization: Bearer $TOKEN" -H "Idempotency-Key: films-2026-12-22" -d '{"force": true}' "$NAS/api/v1/collections/films/archive"
```

You should see the job with its number in `id`, its tape in `tapes`, and `"state":"queued"`, or `running` or `waiting` if a drive is free. On **Jobs**, it looks like any other, and you have to [insert its tape](tapes.md#insert-a-tape).

- If nothing waits, or a job for the collection is there already, the answer is an error with the code `conflict` and a sentence that says why.
- `Idempotency-Key` is a text of your choice for this one action. If the connection breaks and the script sends the same request with the same key again, there is still only one job.
- Without `{"force": true}`, the job is added only if enough waits for a new tape.

Other jobs begin with `POST /api/v1/jobs`. [Find and restore](restore.md#with-the-api) has the example of a restore.

## Follow what happens

Do not ask again and again whether a job is done. This request stays open and prints each change as it comes, until you press Ctrl+C:

```sh
curl -N -H "Authorization: Bearer $TOKEN" "$NAS/api/v1/events"
```

You should see `event: stale` at once. It means: load what you need now, for example with `GET /api/v1/jobs`, and follow the changes from here on. Then there is an event for each change, with its name and the data in JSON:

```text
event: job.updated
id: 48211
data: {"id":57,"kind":"write","title":"Films: 7 new items → Vol. 1", …
```

`job.updated` comes when a job goes on to its next step, waits for a tape or is done; `state` in the data says which. `problem.opened` comes when tapeshelf needs an answer. A `heartbeat` comes every 25 seconds, so if you hear nothing for a minute, connect again. [api.md](../api.md#event-stream) lists all events.

## A token for a tape drive

A script that sets up [a computer with a tape drive](another-computer.md) can make its token too. That takes a token in `TOKEN` that can do **Everything**:

```sh
curl -H "Authorization: Bearer $TOKEN" -d '{"name": "Workshop drive", "scopes": ["drive"]}' "$NAS/api/v1/tokens"
```

You should see the new token in `secret`. It is shown only this once. Revoke the one with **Everything** afterwards, if the script does not need it any more.

## Home Assistant

Home Assistant can read tapeshelf with its integration for REST sensors, without an add-on. Give it a token that can only **Read status**, let it get `/api/v1/overview` every few minutes with the header `Authorization: Bearer` and the token, and take the numbers that you want to see: `waiting.bytes` is what is not on tape yet, `one_copy.too_few` how many volumes lack a copy, and `tape_changes` the tapes that you have to insert. `/api/v1/problems?open=true` has the open problems. To start a scan from an automation, use a REST command for `POST /api/v1/scan`, with a token that can **Queue jobs**. For a message on your phone you need none of this: [Notifications](settings.md#notifications) sends it.

## The reference

[api.md](../api.md) has every endpoint, every error and the rules for retries. `GET /api/v1/openapi.yaml` returns the same for programs, for example to make a client in your language. Within version 1, nothing that is there goes away or gets another meaning, so a script goes on working after an upgrade; new fields can come, and a script should ignore those that it does not know.

## What was tried

On 2026-12-22, a token was made and revoked in the browser, and the requests of this page were sent with `curl` to tapeshelf with `TAPESHELF_DEV=1`, which has one simulated drive. A test sends the examples to a running tapeshelf each time the program changes. Not tried:

| What | Why |
| --- | --- |
| Home Assistant | none was there. The names in the paragraph are those of the answers of tapeshelf |
| a request through a reverse proxy | the examples went directly to tapeshelf |
