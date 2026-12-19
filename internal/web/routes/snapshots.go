package routes

// The snapshots of a collection.

func Snapshots(id string) string { return collection(id) + "/snapshots" }

// CollectionSnapshot takes a snapshot now.
func CollectionSnapshot(id string) string { return collection(id) + "/snapshot" }
