package routes

import (
	"net/url"
	"strconv"
)

// The places and the trips between them.

func Trips() string { return "/trips" }

// Trip is where the changes of a trip go. It has no page of its own.
func Trip(id int64) string { return Trips() + "/" + strconv.FormatInt(id, 10) }

// TripPack says that the tapes have left, and TripArrive that they are there.
func TripPack(id int64) string   { return Trip(id) + "/pack" }
func TripArrive(id int64) string { return Trip(id) + "/arrive" }

// Places takes a new place. Its list is on the page Trips.
func Places() string         { return "/places" }
func Place(id string) string { return Places() + "/" + url.PathEscape(id) }
