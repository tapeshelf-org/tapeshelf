# Summaries and exporters

tapeshelf knows the names of your files, but not what they are. This page is for a collection of games, films or scanned papers that you want to see with titles and pictures. After it, you can look through the collection, and through each of its tapes, as through a catalogue.

> [!WARNING]
> tapeshelf has never used a real tape drive. These steps were followed with the simulated drive of tapeshelf. Until the runs in [hardware-runs.md](../hardware-runs.md) are done, do not delete anything because tapeshelf has it on a tape.

The pictures show tapeshelf with made-up data, the household of its demo mode.

## What a summary is

A summary has an entry for each game or film: its title, a picture, a description, the year, and whatever else is known. tapeshelf gets it from an exporter, a small program that runs in a container of its own beside tapeshelf. You choose one for a collection of the kind Archive or Photos. Without one, nothing is missing: files are archived and restored in the same way.

![The page Summary of the collection Retro Games, with a search, menus and the covers of the games](screenshots/37-CollectionSummary.png)

You can use the summary to:

- look through what you have, also what is only on tape;
- find a game by its title, although its file has another name;
- open a tape in years, without tapeshelf, and see what is on it.

There are two exporters that you can use as they are. Both are in the repository [tapeshelf-org/exporters](https://github.com/tapeshelf-org/exporters):

| You have | Take |
| --- | --- |
| a list of your files, or the patience to write one | the sample exporter, which reads a table. The next step sets it up |
| a server with [RomM](https://github.com/rommapp/romm) for your games | the exporter for RomM. [Its README](https://github.com/tapeshelf-org/exporters/blob/main/romm/README.md) says how to start it; then go on with [step 3](#3-tell-the-collection) |
| something else that knows your files | one that you or somebody else writes. [exporters.md](../exporters.md) says how |

## 1. Write a table

Make a folder `films` beside your `compose.yml`, and in it the file `entries.csv`. Any spreadsheet can save one: choose CSV, UTF-8, with commas.

```csv
path,title,year,description,picture,Director,Genre
films/Faust (1926).mkv,Faust,1926,A scholar makes a bargain that he regrets.,faust.jpg,F. W. Murnau,Horror
films/Nosferatu (1922).mkv,Nosferatu,1922,A young man sells a house to a count.,,F. W. Murnau,Horror
films/The General (1926).mkv,The General,1926,An engine driver follows the thieves of his locomotive.,,Buster Keaton; Clyde Bruckman,Comedy
```

- `path` is the file or the folder as tapeshelf sees it, without `/storage/` in front. `/storage/films/Faust (1926).mkv` is `films/Faust (1926).mkv`. Capital letters count. It is the only column that has to be there.
- `picture` is the name of a JPEG, PNG or WebP file in the same folder. Leave it empty if you have none.
- Columns with other names, here `Director` and `Genre`, are shown with the entry. If a value is there more than once, the summary gets a menu for the column.

[The README of the sample exporter](https://github.com/tapeshelf-org/exporters/blob/main/sample/README.md) has the other columns, for example those for several versions of one film.

## 2. Start the exporter

Get the exporters into the folder `exporters` beside your `compose.yml`:

```text
git clone https://github.com/tapeshelf-org/exporters
```

Add this service to `compose.yml`, below the one of tapeshelf and with the same indentation:

```yaml
services:
  # tapeshelf: stays as it is
  films:
    build: ./exporters/kit
    image: tapeshelf/exporter
    pull_policy: build
    restart: unless-stopped
    read_only: true
    cap_drop: [ALL]
    security_opt: ["no-new-privileges:true"]
    volumes:
      - ./exporters/sample:/exporter:ro
      - ./films:/table:ro   # your table and the pictures
      - /tmp
    environment:
      FOLDER: /table
      # CALLED: document documents   # if they are no films
```

The exporter has no `ports`, so only tapeshelf can reach it. It sees nothing but the table, and it runs as a user without rights, so everybody must be allowed to read the files in `films`. Start it, and ask it once without changing anything:

```sh
docker compose up -d
docker compose exec tapeshelf tapeshelf exporter check --folder films http://films:8080
```

You should see how many entries it has, and "No problems." at the end. `0 are not in the folder films` means that every path begins as the paths of the collection do. If something is wrong, the lines above the end say what.

## 3. Tell the collection

1. Open **Collections**, and press **Settings** at the collection.
2. In the section **Exporter**, type the address into **Address**: `http://films:8080`. The name is that of the service in `compose.yml`.
3. Press **Test**. You should see the name of the exporter, such as "✓ sample, version 1, answered". If not, the line says what is wrong.
4. Press **Save** at the top of the page.
5. Press **Update now**. You should see how many entries and pictures came, and how many items have no entry. That number is no mistake: an item without an entry is archived like any other.

**What was left out** lists the lines of the table that could not be used. An entry "for a file that the collection does not have" has a wrong path. If a picture is missing, look into the log of the exporter with `docker compose logs films`.

After a change of the table, press **Update now** again. You need not do it for the tapes: tapeshelf asks the exporter by itself before each job that writes files.

> [!WARNING]
> Use only an exporter that you trust. It cannot change your files or a tape. But it can bring a page of its own for the summary, and such a page could send your titles and paths to somebody else.

## 4. Look at the summary

**Open the summary** leads to the page **Summary**. Later you find it on **Collections**, with **Summary** at the collection.

- The search looks into titles, descriptions, tags and all other columns. The menus beside it come from the columns of your table.
- An entry says on which tape it is, or "not on tape yet".
- Several versions of one thing are a stack with their number.

Click an entry:

![The page Summary with an open entry: its versions, its tape, its description and the button to restore it](screenshots/46-CollectionSummaryPanel.png)

You should see its tapes and where they are, its path, and everything that the exporter said. **Restore** leads to **Files › Search** with this entry ticked; [Find and restore](restore.md#where-it-goes) goes on from there. The search on that page finds entries by their title, too, in the box **In summaries**.

The menu **Tape** above the entries shows only what is on one tape. No drive is needed for that, and the tape can stay on its shelf.

If you delete a file from the NAS, and the exporter does not name it any more, its entry stays as long as a tape has the file.

## On the tape

Each tape that is written from now on gets the summary of what is on it, with the pictures.

- With tapeshelf, scan [the code on the case](copies.md#the-code-on-a-case) with your phone. The page of the tape has a link **Summary**. The same link is in the details of a tape on **Tapes**.
- Without tapeshelf, open `_tapeshelf/summary/index.html` from the tape in a browser. It needs no network and no server. [Reading a tape without tapeshelf](without-tapeshelf.md) says how to get to the files on a tape.

A tape keeps the summary that it got until something is written to it again. A tape that was full before the collection had an exporter has none, and gets none.

## If the exporter does not answer

Your tapes do not wait for an exporter. If it is off, too slow or sends nonsense, the job writes the files all the same, with the last good summary. Its step **Summary** on **Jobs** has a warning with the reason.

![The page Summary after a failure: the reason, the day of the summary that is shown, and Try again](screenshots/38-CollectionSummaryFailed.png)

The page **Summary** says the same: why it failed, and from which day the summary is that you see. A message goes out too, once for each collection, if you have switched on **An exporter has failed** in **Settings › Notifications**.

| It says | Do this |
| --- | --- |
| nothing answers at this port | Look whether the container runs: `docker compose ps`. The port is 8080 |
| there is no server with this name | Compare the name in **Address** with that of the service in `compose.yml` |
| `entries.csv` has no column with the name path | The first line of the table must have the names of the columns, and the file must have commas between them |
| `entries.csv` cannot be read | Save the table as UTF-8, and let everybody read the file |
| that it took too long | Choose more minutes in **Wait at most**, in the settings of the collection |

Then press **Try again**. You should see the new summary, and the warning is gone.

## Stop using it

**Remove exporter**, in the settings of the collection, ends it. The entries of files that a tape has stay in the catalog, and the tapes keep what is on them. The other entries are deleted. After that, you can take the service out of `compose.yml`.

## What was tried

On 2026-12-22, these steps were followed in a browser on tapeshelf, started with `make run`, which has one simulated LTO-5 drive, with a collection of eight films. The sample exporter ran first with its own table and then with one like that above. The address was wrong at first; then the test, the update, the summary, an entry with two versions and the search were seen. A tape was written, and its page was opened from the files of the simulated tape. The exporter was stopped, and another tape was written without it. Then **Try again**, a table without the column `path`, one with a wrong path and one with a missing picture were tried, and the exporter was removed. A test runs the table and the check above each time the program changes. Not tried:

| What | Why |
| --- | --- |
| tapeshelf and the exporter as two services of one `compose.yml` | the service `films` ran in Docker, but tapeshelf ran beside it without a container |
| the exporter for RomM | no RomM was there. Its README says with which version it was tried |
| the code on a case, with a phone | the page behind it was opened in a browser |
| a real drive and real tapes | none was there |
