# The sample exporter

It describes files from a table that you write yourself, in any spreadsheet or editor. It needs no programming, and it is the example for exporters on the kit. `docs/exporters.md` has the contract that it follows.

Put these three things into one folder:

- `exporter.py`, from here;
- `entries.csv`, the table, in UTF-8 with commas between the columns;
- the pictures, if you have any: JPEG, PNG or WebP.

| Column | Meaning |
| --- | --- |
| `path` | The file or folder, below the storage folder of tapeshelf. The only column that has to be there |
| `title`, `subtitle`, `year`, `description` | What they say |
| `picture` | The name of the picture, seen from the folder of the table |
| `tags` | Several are separated by `;` |
| `group`, `edition` | Rows with the same `group` are versions of one thing, and the summary shows them as a stack. `edition` says which version it is, such as `Restored in 1995` |
| any other | A field with this name, which needs a letter from a to z before any digit. A value can have several parts, separated by `;`. If a value occurs more than once in the column, not counting other versions of the same thing, the summary gets a menu for it |

Nothing is required except `path`: without a title, the summary shows the name of the file.

## Films

The table beside this file is an example. It begins like this:

```csv
path,title,subtitle,year,description,picture,tags,group,edition,Director,Genre,Minutes
films/Nosferatu (1922).mkv,Nosferatu,A Symphony of Horror,1922,"A young man sells a house to a count who never appears by day.",pictures/nosferatu.png,silent,nosferatu,First cut,F. W. Murnau,Horror,94
films/Nosferatu (1922) 1995.mkv,Nosferatu,A Symphony of Horror,1922,"The same film, with the colours of its first night.",pictures/nosferatu.png,silent,nosferatu,Restored in 1995,F. W. Murnau,Horror,94
films/The General (1926).mkv,The General,,1926,"An engine driver follows the thieves of his locomotive.",,silent,,,Buster Keaton; Clyde Bruckman,Comedy,79
```

## A folder of documents

The same program, with another table. Set `CALLED` to what one entry and several are called: `CALLED="document documents"`.

```csv
path,title,subtitle,year,Kind,Person,Place,Pages
home/scans/scan-2207.tif,Letters from Vilnius,"From aunt Maria, 1946 to 1948",1946,Letter,Helena,Vilnius,31
home/scans/scan-0114.tif,Marriage certificate of Helena and Stanisław,Civil registry office,1955,Certificate,Helena; Stanisław,Łódź,2
home/scans/house,Building permit for the house,With the drawings of the architect,1974,Permit,Stanisław,Luboń,12
```

## Try it

With Python 3.9 or newer, from the folder `exporters`:

```sh
PYTHONPATH=kit HOST=127.0.0.1 python3 sample/exporter.py
```

`FOLDER` names another folder with a table, and `PORT` another port than 8080. In a second window:

```sh
tapeshelf exporter check --folder films http://localhost:8080
```

The table is read for every request, so a change needs no restart. "Running an exporter" in `docs/exporters.md` shows how to run it beside tapeshelf.
