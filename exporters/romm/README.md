# The exporter for RomM

It describes the games of a [RomM](https://github.com/rommapp/romm) server: title, platform, year, summary, genres, developers, publishers, players, regions, languages, rating and cover, with a link to the game in RomM. It only reads from RomM, and needs nothing but the kit. `docs/exporters.md` has the contract that it follows.

It was tried with RomM 5.5.2 of December 8, 2026, with 26,000 games of 23 platforms. The automatic tests use a made-up server that answers like it, `madeup.py`. An older or newer RomM can differ.

## Set it up

1. **A token.** In RomM, open the settings "Client API Tokens" and create one with the permissions `roms.read` and `platforms.read`, and no others. It begins with `rmm_`, and RomM shows it only once. If it has an expiry date, the exporter fails from that day on and says so. Write it into a file that the user 65534 of the container can read:

   ```sh
   mkdir -m 700 secrets
   printf '%s\n' 'rmm_…' > secrets/romm_token
   chmod 644 secrets/romm_token
   ```

2. **Where the library is.** `ROMM_LIBRARY_PREFIX` is the folder that RomM has as `/romm/library`, as tapeshelf sees it below its storage folder. If RomM has the volume `/mnt/nas/games/retro:/romm/library`, and tapeshelf has `/mnt/nas/games:/storage/games:ro`, it is `games/retro`. A game that RomM knows as `roms/gba/Golden Sun.gba` then is `games/retro/roms/gba/Golden Sun.gba`.

3. **The container**, beside tapeshelf in its `docker-compose.yml`:

   ```yaml
   services:
     # tapeshelf:  as in compose.yml
     romm-exporter:
       build: ./exporters/kit
       image: tapeshelf/exporter
       pull_policy: build
       restart: unless-stopped
       read_only: true
       cap_drop: [ALL]
       security_opt: ["no-new-privileges:true"]
       volumes:
         - ./exporters/romm:/exporter:ro
         - /tmp   # room for the bundle, up to 8 GiB
       environment:
         ROMM_URL: http://192.0.2.10:8080
         ROMM_TOKEN_FILE: /run/secrets/romm_token
         ROMM_LIBRARY_PREFIX: games/retro
         ROMM_PUBLIC_URL: https://romm.example
       secrets: [romm_token]

   secrets:
     romm_token:
       file: ./secrets/romm_token
   ```

4. **Try it** without writing anything, with the folder of the collection:

   ```sh
   docker compose up -d romm-exporter
   docker compose exec tapeshelf tapeshelf exporter check --folder games/retro http://romm-exporter:8080
   docker compose logs romm-exporter
   ```

5. In tapeshelf, open the settings of the collection, set the address of the exporter to `http://romm-exporter:8080`, and press "Update now". If its folder is the whole library, with `roms` and then the platforms in it, set the items to 3 levels below it. Otherwise `roms` is one item, and an item has to fit on one tape.

| Variable | Meaning |
| --- | --- |
| `ROMM_URL` | The address of RomM, as the container of the exporter reaches it. It must lead to RomM itself, without a redirect or the sign-in page of a proxy. `localhost` would be the container. Required |
| `ROMM_TOKEN_FILE` | The file with the token. Required |
| `ROMM_LIBRARY_PREFIX` | See above. Empty if RomM's library is the storage folder itself |
| `ROMM_PUBLIC_URL` | The address of RomM in your browser, for the links. Otherwise they have `ROMM_URL` |
| `ROMM_RESOURCES_DIR` | RomM's folder `/romm/resources`, if you mount it into the container read-only, such as `/mnt/nas/romm/resources:/resources:ro`. The covers are read from there then, and not from the web server of RomM |

For an `https` address with a certificate of your own authority, mount the certificate and set `SSL_CERT_FILE` to it.

## What it does

- It asks RomM for everything anew each time, and reads the variables and the token each time, so a new token needs no restart.
- An entry is a game of RomM: a file, or a folder if it has several files. With several versions of a game, each is an entry, and the summary shows them as one stack.
- **Versions of a game** are the files of one platform with the same id of the game, and RomM has up to ten of these ids. The first one that a game has counts, in this order: IGDB, ScreenScraper, MobyGames, LaunchBox, RetroAchievements, Hasheous, TheGamesDB, Flashpoint, Steam and GOG. A game that RomM has not recognised has no id, and is a version of another one with the same title. Two files of one game can stay apart if RomM has found them at different services. If RomM has the wrong id for a game, it is in the stack of another one; its own title and the name of its file are there, and the cure is to correct the game in RomM.
- What a version is called comes from the regions, the revision, the version, the languages and the tags that RomM has read from the name of the file, such as "Europe, Rev 1, English, French".
- These are not in the summary: games outside of the folders of the collection, games on a shelf that have no file, games whose files are gone, and games that the user of the token has hidden or may not see.
- "Company" is there only if RomM does not know which company is the developer and which the publisher. That is so for games that were scanned long ago.
- The picture is the small cover. If one is missing, too large or no picture, only that game has none. All covers together can have 7 GiB, and the games after that have none. The log says how many that were.
- If something is wrong with the whole list, such as the token or a game list that breaks off, tapeshelf gets an error and keeps its last summary.
- **The token** goes to the host in `ROMM_URL` and to no other. The exporter follows no redirect, and fetches no cover from another server. The token is in no log, no error and no bundle. With `http://`, everyone in the same network could read it on its way.

A real RomM with 26,000 games took 4 minutes, with 2.4 GB of covers over the network. Against the made-up server, 50,000 games took 8 seconds and 70 MB of memory. If 10 minutes are not enough, mount the folder with the covers, or give the exporter more time in the settings of the collection. tapeshelf makes its own small pictures after that, which takes longer still, but nothing waits for it: until then the page shows the titles.

## Without RomM

`madeup.py` plays a RomM with a few invented games, whose token is `rmm_madeup`. From the folder `exporters`, in two windows:

```sh
python3 romm/madeup.py
```

```sh
echo rmm_madeup > /tmp/romm_token
PYTHONPATH=kit HOST=127.0.0.1 ROMM_URL=http://127.0.0.1:8090 ROMM_TOKEN_FILE=/tmp/romm_token ROMM_LIBRARY_PREFIX=games/retro python3 romm/exporter.py
```

Then `tapeshelf exporter check --folder games/retro http://localhost:8080` shows what tapeshelf gets.
