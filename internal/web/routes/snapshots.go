package routes

// The snapshots of a collection.

func Snapshots(id string) string { return collection(id) + "/snapshots" }
