package routes

import "net/url"

// The pages about tapes. Tape is the list with the details of one.

func Tapes() string { return "/tapes" }

func Tape(id string) string { return "/tapes/" + url.PathEscape(id) }

func TapeCopy(id string) string { return Tape(id) + "/copy" }
