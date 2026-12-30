package copy

// The box with the patterns of names that are always left out; docs/product.md, "Names
// that are always left out".
const (
	LeftOutTitle      = "Always left out"
	LeftOutRemove     = "Remove"
	LeftOutAdd        = "Add"
	LeftOutAddLabel   = "Add a pattern"
	LeftOutAddExample = "Add a pattern, e.g. *.iso"
	LeftOutNone       = "Nothing is left out by its name."
	LeftOutHow        = "A name that ends with / leaves out folders, any other one files, at any depth. * stands for any characters, ? for one."
	LeftOutUncounted  = "The next scan counts what they leave out."
)

// LeftOutAmount says how much the patterns left out at the last scan, and when it began:
// "3.2 GB left out this way, counted on Dec 17, 21:05."
func LeftOutAmount(amount, at string) string {
	return amount + " left out this way, counted " + at + "."
}

// LeftOutSkipped names the patterns that have left out folders with snapshots.
func LeftOutSkipped(patterns string, one bool) string {
	if one {
		return patterns + " has the snapshots of a NAS. No scan looks into it, so its size is not known."
	}
	return patterns + " have the snapshots of a NAS. No scan looks into them, so their size is not known."
}

// LeftOutUnread names the patterns that leave out something that the last scan could not read.
func LeftOutUnread(patterns string) string {
	return "Not everything that is left out by " + patterns + " could be read, so its size is not known. That is no problem, because it goes on no tape."
}

// LeftOutLater names the patterns that the last scan has not counted yet.
func LeftOutLater(patterns string, one bool) string {
	if one {
		return patterns + " is counted at the next scan."
	}
	return patterns + " are counted at the next scan."
}
