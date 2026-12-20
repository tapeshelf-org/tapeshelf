-- 1 after the catalog came back from the tapes, until a scan has found the files of the folder.
-- Until then nobody knows whether the NAS is there, so a missing file does not count as
-- deleted without a question, and nothing of the folder goes on tape by itself.
ALTER TABLE folders ADD COLUMN unseen INTEGER NOT NULL DEFAULT 0 CHECK (unseen IN (0, 1));
