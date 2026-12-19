package routes

// The pages about files.

func Files() string { return "/files" }

func CollectionFiles(id string) string { return collection(id) + "/files" }

func TapeFiles(id string) string { return Tape(id) + "/files" }

func Restore() string { return "/restore" }
