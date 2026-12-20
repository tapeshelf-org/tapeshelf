-- The other computer that has a drive, for a drive of tapeshelf drive-agent; see
-- docs/drive-agent.md. It is '' for a drive of this computer. The registry
-- writes it whenever the drive is found, so a drive that is gone still says
-- which computer has to be switched on.
ALTER TABLE drives ADD COLUMN computer TEXT NOT NULL DEFAULT '';
