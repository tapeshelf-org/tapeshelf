package routes

import "net/url"

// The pages about collections.

func Collections() string { return "/collections" }

// collection is what the URLs of everything about one collection begin with.
func collection(id string) string { return Collections() + "/" + url.PathEscape(id) }

func CollectionNew() string { return "/collections/new" }

func CollectionSettings(id string) string { return collection(id) + "/settings" }

func Changes() string { return "/changes" }
