package copy

// A computer with a drive that tries to connect with a token that is not valid here, and that somebody can
// accept. The card is on the first page of the setup, in Settings › Drives and on the page Recovery. See "A computer
// that knocks" in docs/drive-agent.md.
const (
	Knocks         = "Computers that want to connect"
	KnockWants     = "Wants to connect"
	KnockRevoked   = "Token revoked"
	KnockAccepted  = "Accepted"
	KnockAccept    = "Accept this computer"
	KnockCode      = "Code"
	KnockProgram   = "Program"
	KnockFirst     = "First try"
	KnockLast      = "Last try"
	KnockNoName    = "it does not say it"
	KnockName      = "Name"
	KnockWhy       = "It has a token that this tapeshelf does not know. That is how it looks after the catalog was lost, or if the computer belongs to another tapeshelf. If it is yours, accept it: then the token that it has counts here too, only for connecting a drive."
	KnockCompare   = "Accept it only if it is your computer. Its log has the same code. Look there, in the folder with compose.agent.yml:"
	KnockLog       = "docker compose -f compose.agent.yml logs --tail 20"
	KnockNoCode    = "If the log has no code, because the program there is older, compare the address, and whether the log says at the time of the first try that tapeshelf does not take this computer."
	KnockClaim     = "The name and the program are only what the computer says about itself. Whoever is accepted gets the files that jobs write to its drive."
	KnockConnects  = "It connects by itself at its next try. That can take a minute. Then this page shows its drive."
	KnockNewToken  = "A token that was revoked cannot be accepted. If this is your computer, make a new token and store it there."
	KnockMakeToken = "Make a new token"
)

// KnockTitle names a computer that knocks. name is what it calls itself, or "", and address may be "" too.
func KnockTitle(name, address string) string {
	switch {
	case name != "":
		return name
	case address != "":
		return "A computer at " + address
	}
	return "A computer without a name"
}

// KnockAddress is from where it comes. proxy is the address of the reverse proxy, or "".
func KnockAddress(address, proxy string) string {
	switch {
	case proxy == "":
		return address
	case address == "":
		return "not known, because the reverse proxy " + proxy + " does not say it"
	}
	return address + ", as the reverse proxy " + proxy + " says"
}

// KnockBefore warns that the same token has come from two addresses.
func KnockBefore(address string) string {
	return "The same token came from " + address + " a moment ago. If that is not the same computer, somebody has a copy of the token: do not accept it, and make a new one."
}

// KnockRevokedAt says which token it is. at is such as "Dec 18, 20:59".
func KnockRevokedAt(token, at string) string {
	return "Its token is the one with the name “" + token + "”, which was revoked here on " + at + "."
}

// ComputerAccepted is the name of the token of a computer that somebody has accepted, in the list of the
// tokens and wherever a token is named.
func ComputerAccepted(name, address string) string { return KnockTitle(name, address) + ", accepted" }
