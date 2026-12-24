package copy

// The page about places and trips.
const (
	Trips      = "Places & trips"
	TripsIntro = "Copies only protect you when they live somewhere else. Plan the trip here and confirm when the tapes arrive."
)

// The next trip.
const (
	TripNext         = "Next trip"
	TripProposed     = "A proposal. It is kept as soon as you change something."
	TripFrom         = "From"
	TripTo           = "To"
	TripWhen         = "When"
	TripDayOver      = "This day is over."
	TripTake         = "Take with you"
	TripNothing      = "No tape has to go there now."
	TripOtherTape    = "Another tape"
	TripOtherExample = "such as T005"
	TripPut          = "Put on the list"
	TripOnePlace     = "There is only one place, so every copy is there. Add a second one under “Places”: the home of your family or a friend, or an office. Then tapeshelf proposes which tapes to take."
	TripHowTo        = "“Mark as packed” records which tapes left. On arrival, scan the QR code on each case with your phone, or confirm here. Tapes are not encrypted, so any LTFS drive can read them; encrypt anything private before it goes to tape."
	TripPack         = "Mark as packed"
	TripArrive       = "Confirm arrival"
	TripNotReady     = "Nothing on the list can be packed yet."
	TripDetails      = "Details"
)

func TripRoute(from, to string) string { return from + " → " + to }

// Why a tape cannot be packed yet, and others that could come along.
const (
	TripInDrive     = "It is in the drive. Eject it first."
	TripNotComplete = "It is not finished: something on it is missing or was not read back yet."
	TripBelongs     = "It belongs there too, but it is not on the list."
	TripNotMade     = "Not made yet, and no job makes it."
	TripNotMadeBuy  = "Not made yet: no blank tape is left that isn't planned, so buy one more."
	TripMakeCopy    = "Make this copy"
)

// TripNotMadeWhy has the reason as on the page Jobs.
func TripNotMadeWhy(why string) string { return "Not made yet: " + why + "." }

func TripNotMadeBuyBy(day string) string {
	return "Not made yet: no blank tape is left that isn't planned. Buy one by " + day + " to take it too."
}

func TripJobQueued(job, place string) string {
	return "Job #" + job + " makes it, " + place + " in the queue"
}
func TripJobMakes(job string) string { return "Job #" + job + " makes it" }

// TripJobReady follows one of these. late means that the trip is over by then.
func TripJobReady(day string, late bool) string {
	text := ", ready about " + day
	if late {
		text += ", after this trip"
	}
	return text
}
func TripJobNeeds(job string) string { return "Job #" + job + " needs it in the drive" }

func TripCopy(volume, copy string) string { return volume + " · copy " + copy }

// What comes back.
const (
	TripBack     = "Bring back"
	TripBackNone = "Nothing is due."
)

func TripBackWhy(from, to string) string {
	return "They belong to " + to + ". A trip goes one way, so plan one from " + from + " when this one is over, or turn this one around."
}
func TripTurn(from, to string) string { return "Plan the way from " + from + " to " + to }

// TripBackLater says when the next tapes have to come back for their check.
func TripBackLater(tapes string, several bool, day string) string {
	check := " has to be read back by "
	if several {
		check = " have to be read back by "
	}
	return "Nothing is due. " + tapes + check + day + ", and tapeshelf proposes the trip before that."
}

// A trip that was packed.
func TripOnTheWay(to string) string { return "On the way to " + to }
func TripPacked(from, day string) string {
	return "Packed at " + from + " on " + day
}

const (
	TripHere       = "It is here"
	TripAllHere    = "All of them are here"
	TripOneHere    = "It is here now"
	TripScan       = "Until you confirm it, a tape counts as being on the way, and protects nothing yet. You can also scan the QR code on its case."
	TripCorrect    = "The list is wrong"
	TripCorrectHow = "Remove the tick from a tape that stayed, or add one that was forgotten. Without any tick, the trip was not packed after all."
)

func TripArrivedAt(at string) string { return "Arrived " + at }
func TripAllHereAsk(tapes, to string) string {
	return "Are " + tapes + " all at " + to + "? tapeshelf then counts them as safe there."
}

// How much has no copy in another place.
const (
	TripRiskPlaces  = "Every copy in one place"
	TripRiskNone    = "Every volume has a copy in another place"
	TripRiskNoneFor = "A fire or a burglary in one place would not take anything for ever."
	TripRiskEmpty   = "Nothing is on tape yet"
	TripRiskLater   = "When it is, this says how much has every copy in one place."
	TripRiskAfter   = "After this trip"
	TripRiskAll     = "nothing"
	TripRiskNext    = "Next"
	TripRiskArrived = "when everything on the way has arrived"
	TripRiskAnd     = " and "
)

func TripRiskAt(place string) string { return "Every copy at " + place }

// TripRisk says what a fire would take. volumes has the noun. partly means that there are other copies of
// some files of them.
func TripRisk(volumes string, one, partly bool, place string) string {
	return volumes + tripRiskHave(one, partly) + " no copy anywhere else. A fire or burglary at " + place + " would take this data."
}

// TripRiskBy is for several places, which are listed below it.
func TripRiskBy(volumes string, one, partly bool) string {
	return volumes + tripRiskHave(one, partly) + " every copy in one place. A fire or burglary there would take this data."
}

func tripRiskHave(one, partly bool) string {
	have := " have"
	if one {
		have = " has"
	}
	if partly {
		have += " files with"
	}
	return have
}
func TripRiskGoes(tapes string, several bool, to string) string {
	if several {
		return "when " + tapes + " go to " + to
	}
	return "when " + tapes + " goes to " + to
}
func TripRiskCopy(volume, copy, size string) string {
	return "Copy " + copy + " of " + volume + " covers " + size + " more for one blank tape"
}

// The places.
const (
	Places          = "Places"
	PlaceDrive      = "the drive is here"
	PlaceName       = "Name"
	PlaceDistance   = "Distance in km"
	PlaceSave       = "Save"
	PlaceMoveDrive  = "The drive is here now"
	PlaceDelete     = "Delete"
	PlaceAdd        = "Add a place" // also a link next to the place of a copy
	PlaceAddExample = "Add a place, e.g. Office"
	PlaceAddButton  = "Add"
	PlacesNote      = "Names only, no addresses. Each collection's settings say where its copy 2 lives."
)

func PlaceKm(km string) string { return km + " km" }
func PlaceMoveDriveAsk(name string) string {
	return "Is the drive at " + name + " now? New tapes then begin there. Tapes stay where they are until you say something else."
}
func PlaceDeleteAsk(name string) string { return "Delete the place " + name + "?" }

// The trips that are over.
const (
	TripHistory     = "History"
	TripHistoryNone = "No trip has ended yet."
	TripDate        = "Date"
	TripWay         = "Trip"
	TripTapes       = "Tapes"
)
