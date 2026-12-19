package routes

// The photos of a collection.

func Photos(id string) string { return collection(id) + "/photos" }
