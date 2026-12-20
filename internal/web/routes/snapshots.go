package routes

import "net/url"

// The snapshots of a collection.

func Snapshots(id string) string { return collection(id) + "/snapshots" }

// SnapshotsAsOf is Snapshots with one that is already chosen in the form for a restore.
// time is written as in the API, such as "2026-09-30T00:00:00Z".
func SnapshotsAsOf(id, time string) string {
	return Snapshots(id) + "?" + url.Values{"as_of": {time}}.Encode()
}

// SnapshotsRestore is what it takes to restore a folder as it was in a snapshot. The form that
// asks for it has as_of and path, the folder, as its fields.
func SnapshotsRestore(id string) string { return Snapshots(id) + "/restore" }

// SnapshotsFolder is SnapshotsAsOf with the folder too.
func SnapshotsFolder(id, time, path string) string {
	return Snapshots(id) + "?" + url.Values{"as_of": {time}, "path": {path}}.Encode()
}

// SnapshotsRestoreOf is SnapshotsRestore with the fields.
func SnapshotsRestoreOf(id, time, path string) string {
	return SnapshotsRestore(id) + "?" + url.Values{"as_of": {time}, "path": {path}}.Encode()
}

// SnapshotCopy writes the newest snapshot to another copy now.
func SnapshotCopy(id string) string { return collection(id) + "/snapshot/copy" }

// CollectionSnapshot takes a snapshot now.
func CollectionSnapshot(id string) string { return collection(id) + "/snapshot" }
