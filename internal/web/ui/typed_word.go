package ui

// ConfirmField is the field of TypedWord in the request.
const ConfirmField = "confirm"

// TypedWordProps is an action that wants a word.
type TypedWordProps struct {
	ID          string // of the form
	URL, Target string
	Action      string // the field "action", if the address has several of them
	Word        string // what has to be typed, in capital letters
	Label, Hint string // of the field. One of them says the word
	Button      string
}
