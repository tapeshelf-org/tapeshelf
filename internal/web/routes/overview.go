package routes

import "net/url"

// The first page.

func Overview() string { return "/" }

// The decisions about a new drive, whose serial number is the argument.

func DriveAdopt(serial string) string   { return drive(serial) + "/adopt" }
func DriveDismiss(serial string) string { return drive(serial) + "/dismiss" }

func drive(serial string) string { return "/drives/" + url.PathEscape(serial) }
