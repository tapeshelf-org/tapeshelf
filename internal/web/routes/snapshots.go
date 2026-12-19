package routes

import "net/url"

// The snapshots of a collection.

func Snapshots(id string) string { return collection(id) + "/snapshots" }

// SnapshotsAsOf is Snapshots with one that is already chosen in the form for a restore.
// time is written as in the API, such as "2026-09-30T00:00:00Z".
func SnapshotsAsOf(id, time string) string {
	return Snapshots(id) + "?" + url.Values{"as_of": {time}}.Encode()
}

// CollectionSnapshot takes a snapshot now.
func CollectionSnapshot(id string) string { return collection(id) + "/snapshot" }
