"""Describes the files that a table lists: entries.csv, in the folder FOLDER or beside this
program. README.md says what its columns mean."""

import csv
import os
import re

from tapeshelf_exporter import Error, serve

FOLDER = os.environ.get("FOLDER") or os.path.dirname(os.path.abspath(__file__))
KNOWN = ("path", "title", "subtitle", "year", "description", "picture", "tags", "group", "edition")


def several(text):
    return [part.strip() for part in text.split(";") if part.strip()]


def number(text):
    return int(text) if re.fullmatch("[1-9][0-9]{0,8}", text) else None


def export(request, items, out):
    try:
        with open(os.path.join(FOLDER, "entries.csv"), newline="", encoding="utf-8-sig") as file:
            table = csv.DictReader(file, restval="")
            rows, labels = list(table), table.fieldnames or []
    except (OSError, UnicodeDecodeError, csv.Error) as error:
        raise Error(f"entries.csv cannot be read: {error}")
    if "path" not in labels:
        raise Error("entries.csv has no column with the name path")

    # Every other column is a field, and a filter if one of its values is there
    # twice. Versions of one thing do not count as two.
    names = {label: re.sub("[^a-z0-9]+", "_", label.lower()).strip("_") for label in labels if label and label not in KNOWN}
    values = {label: [value for _, value in {(row.get("group") or place, value) for place, row in enumerate(rows) for value in several(row[label])}]
              for label in names}
    out.header(entry=os.environ.get("CALLED", "film films").split(), fields=[
        {"name": name, "label": label, "filter": len(set(values[label])) < len(values[label])}
        for label, name in names.items()])
    for row in rows:
        picture = row.get("picture")
        out.entry(row["path"], title=row.get("title"), subtitle=row.get("subtitle"), description=row.get("description"),
                  year=number(row.get("year", "")), tags=several(row.get("tags", "")),
                  picture=out.picture(picture, os.path.join(FOLDER, picture)) if picture else None,
                  group=row.get("group"), edition=row.get("edition"),
                  fields={name: number(row[label]) or several(row[label]) for label, name in names.items() if row[label]})


serve(export, name="sample", version="1")
