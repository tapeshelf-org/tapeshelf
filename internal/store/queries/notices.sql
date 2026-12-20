-- name: GetNoticesSince :one
SELECT at FROM notices_since;

-- name: SetNoticesSince :exec
INSERT INTO notices_since (id, at) VALUES (1, ?);

-- The newest are last.
-- name: ListNotices :many
SELECT * FROM notices ORDER BY id;

-- name: ListNoticeSends :many
SELECT * FROM notice_sends;

-- The last message about a job that still holds.
-- name: GetNoticeAboutJob :one
SELECT * FROM notices WHERE job = ? AND over_at IS NULL AND sent_at IS NOT NULL ORDER BY sent_at DESC, id DESC LIMIT 1;

-- name: AddNotice :one
INSERT INTO notices (event, key, job, found_at) VALUES (?, ?, ?, ?) RETURNING id;

-- name: SetNotice :exec
UPDATE notices SET over_at = ?, begun_at = ?, loud = ?, snoozed_until = ?, title = ?, text = ?, link = ?, sent_at = ? WHERE id = ?;

-- name: DeleteNoticeSends :exec
DELETE FROM notice_sends WHERE notice = ?;

-- name: AddNoticeSend :exec
INSERT INTO notice_sends (notice, channel, state, tries, at) VALUES (?, ?, ?, ?, ?);

-- name: DeleteOldNotices :exec
DELETE FROM notices WHERE over_at < ?;

-- How much of what is on the tapes was written since a time, and read back.
-- name: ListWrittenSince :many
SELECT tapes.prefix, tapes.number, tapes.digits, CAST(sum(tape_files.size) AS INTEGER) AS bytes
FROM tapes JOIN tape_files ON tape_files.tape_id = tapes.id
WHERE tapes.written_at >= sqlc.arg(since) AND tape_files.written_at >= sqlc.arg(since) AND tape_files.verified_at IS NOT NULL
GROUP BY tapes.id ORDER BY tapes.prefix, tapes.number;

-- name: SetChannelMessage :exec
INSERT INTO channel_messages (channel, at, title, status, detail) VALUES (?, ?, ?, ?, ?)
ON CONFLICT (channel) DO UPDATE SET at = excluded.at, title = excluded.title, status = excluded.status, detail = excluded.detail;

-- retries says whether a message that this channel did not take is going to be tried again.
-- name: ListChannelMessages :many
SELECT channel_messages.*, EXISTS (
    SELECT 1 FROM notice_sends JOIN notices ON notices.id = notice_sends.notice
    WHERE notice_sends.channel = channel_messages.channel AND notice_sends.state = 'waiting' AND notice_sends.tries > 0 AND notices.over_at IS NULL
) AS retries
FROM channel_messages;
