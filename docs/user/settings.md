# Settings

This page goes through **Settings**, one page after the other, and says what you would change there and why. Most homes change little: the notifications, the sign-in, and the folder for the backup of the catalog.

The pictures show tapeshelf with made-up data, the household of its demo mode.

| Page | What is there |
| --- | --- |
| [Notifications](#notifications) | how tapeshelf reaches you, and about what |
| [Access & API](#access--api) | who can open tapeshelf, and the tokens for scripts |
| [Catalog & previews](#catalog--previews) | what tapeshelf keeps about files, tape numbers, backups, the daily scan |

What belongs to one collection, such as the number of copies, is in the settings of that collection. [Collections](collections.md#the-settings) explains them. What belongs to your tape drives, and how files get to a tape, is on [Drives](drives.md).

## Here or in compose.yml

You can set most things in two places: on these pages and on **Drives**, or with a variable in `compose.yml`. The variable always wins. A field that a variable has set is locked, and below it you see **🔒 set in compose.yml** and the name of the variable. To change it here, remove the line from `compose.yml` and run `docker compose up -d`.

- [Install](../install.md#all-variables) has the table of all variables.
- What you set here is in the catalog, and so in its backups. It comes back with them.
- A change here counts at once. You need no restart. Press **Save** at the end of the box or of the page; you should see "Saved" and the time.
- Only `compose.yml` can say which folders tapeshelf has, whether it looks for a drive, and at which address it listens.

### Passwords

Secrets cannot be typed in here, because the catalog is on every tape. The password of a mail server and the token of an ntfy server go into a file, and a variable that ends in `_FILE` names it: `TAPESHELF_SMTP_PASSWORD_FILE` and `TAPESHELF_NTFY_TOKEN_FILE`. [Install](../install.md#8-notifications-if-you-want-them), step 8, shows it with a Docker secret.

## Notifications

![Settings, Notifications, with the phone, email, the table of events and the quiet hours](screenshots/29-SettingsNotify.png)

tapeshelf needs you when a tape has to be changed, so set up at least one of these two.

### Phone

Messages to the phone go through [ntfy](https://ntfy.sh), a free service with an app.

1. Install the app ntfy on your phone, and subscribe to a topic with a long name that nobody can guess. On ntfy.sh, whoever knows the name reads your messages.
2. Type its address into **Topic URL**, such as `https://ntfy.sh/` and the name of the topic.
3. Press **Save**, and then **Send a test**. The test goes to what is saved.

You should see ✓ with the time and the name of the server, and the message on your phone. If the app gets nothing although the page has a ✓, compare the topic.

### Email

Fill in **Email to**, **SMTP server** and **User**, and give the password as a file, as [above](#here-or-in-composeyml). Then save and send a test here, too.

### What is sent, and when

**Address of tapeshelf** is the address that you open, such as `https://tapes.example.org`. With it, each message has a link to its page. The codes on new labels use it as well, so set it before you print any; see [The code on a case](copies.md#the-code-on-a-case).

**What to send** has a line for each event, with a tick for the phone and one for email. At first, the phone gets what you should do soon, and email gets the rest, such as the weekly summary.

**Quiet hours** are from 23:00 to 07:00 at first. Problems are sent at any time. Everything else, also a tape that needs changing, waits for the end. The same time twice means no quiet hours. The hours go by the time zone in the variable `TZ`; without it, they are UTC.

Below each channel you see later what became of its last message. For Gotify and other services there is a variable, but no field; see [step 8](../install.md#8-notifications-if-you-want-them) of Install.

## Access & API

![Settings, Access & API, with the sign-in through a proxy and the list of tokens](screenshots/30-SettingsAccess.png)

> [!WARNING]
> tapeshelf has no users and no passwords. Without a sign-in, everybody who can reach its address can do everything, also erase tapes. Do not make it reachable from the internet like that.

The box **Sign-in** says at the top who you are, or **There is no sign-in.** If you want one, a reverse proxy such as Authelia or Authentik does it, and tapeshelf trusts what the proxy says. [Install](../install.md#sign-in-through-a-reverse-proxy) has the steps and examples. The fields are **Trusted proxy**, the address of the proxy alone, and **Header with the user**.

You cannot lock yourself out here: a change after which you would not get in is refused, and the page says so. If a variable has locked you out, [Install](../install.md#if-you-have-locked-yourself-out) has the way back.

**API & tokens** has the tokens for scripts. **New token** makes one, and **Revoke** ends it at once. [Scripts and the API](scripts.md) goes on from here.

**Two separate libraries?** One tapeshelf is for one household. For a second library with its own tapes, start a second tapeshelf with another prefix for its tape numbers.

## Catalog & previews

![Settings, Catalog & previews, with what is kept about each file, the tape numbers and the backups](screenshots/31-SettingsCatalog.png)

This page has several boxes. One **Save** at the end is for all of them, except for **Always left out**, where each change counts at once.

### What is kept about files

**What tapeshelf keeps about every file** lists what is in the catalog and on the tapes. Three of the lines have a tick: **Owner and permissions**, **Type from contents** and **Extended attributes**. Leave the first one on if you want restored files to belong to the same users as before. A change counts for what is written from now on.

### Scans and checks

tapeshelf looks for new files every day at 03:00. Choose another hour if your disks should sleep then, but not 04:00, when the catalog is backed up. **Read every tape back after** is the time until a tape is due for a check, 12 months at first. A check never begins by itself, because you have to insert the tape; see [The yearly check](tapes.md#the-yearly-check).

### Tape numbers

A tape is called T001 because **Prefix** is T and **Digits** is 3. The page shows the number of the next tape and of the next copy. With "original + 100", the copy of T006 is T106, so you see what belongs together. [Copies, places and trips](copies.md) says how a copy is made. Change this before the first tape if you can: tapes that have a number keep it.

### Backup of the catalog

The catalog knows what is on which tape. tapeshelf copies it every night to **Folder** and keeps the newest ones, 30 at first.

1. The folder must exist, and it should be on another disk. [Install](../install.md#6-let-it-back-up-the-catalog), step 6, makes it.
2. Press **Back up now**.

You should see **Last backup** with "just now" and the name of the file. **Download** gets it to your computer. The page warns you if the folder is on the disk of the catalog, because one broken disk would take both. It also says when a collection would put the backups on tape, a new one every night, because the folder is in one of its folders, or in a share that you archive. Press **Leave out** there; the backups go on as before. If the catalog is lost, [Install](../install.md#restore-the-catalog-from-a-backup) says how to bring it back, from a backup or from the tapes.

### Previews and names that are left out

**Previews** says how much room the small pictures of each Photos collection take, and those of the [summaries](summaries.md). **Delete…** frees the room; the previews on the tapes stay. [Photos](photos.md#how-large-and-how-long) explains it.

**Always left out** has names that no collection gets, such as `Thumbs.db`, `node_modules/` or `@Recycle/`, the bin of a share on a QNAP. Type another one, such as `*.iso`, and press **Add**. It counts from the next scan on. [Collections](collections.md#what-is-left-out) lists what is on it from the start, and why.
