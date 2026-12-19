package routes

import "net/url"

// The pages about tapes. Tape is the list with the details of one.

func Tapes() string { return "/tapes" }

func Tape(id string) string { return "/tapes/" + url.PathEscape(id) }

// TapeArrive says that a tape is at a place.
func TapeArrive(id string) string { return Tape(id) + "/arrive" }

func TapeCopy(id string) string { return Tape(id) + "/copy" }

// TapeCheck queues a job that reads the whole tape back.
func TapeCheck(id string) string { return Tape(id) + "/check" }
