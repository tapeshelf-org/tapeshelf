package copy

import "strings"

// A drive on another computer, see docs/drive-agent.md: the card on Overview and Jobs while the
// computer is off, the computers in Settings › Drives, and what a spool says about the way of the
// files there, on Jobs and in Settings › Drives.
const (
	ElsewhereLeaveOn = "Leave it on until they are done, without sleep: a computer that sleeps breaks the connection. You are told when jobs wait for it."

	ElsewhereComputers    = "Computers with drives"
	ElsewhereComputer     = "The computer with the drive"
	ElsewhereComputerFact = "Computer"
	ElsewhereConnected    = "Connected"
	ElsewhereConnecting   = "Connecting"
	ElsewhereOff          = "Not connected"
	ElsewhereBusy         = "Still busy"
	ElsewhereAddress      = "Address"
	ElsewhereSince        = "Connected since"
	ElsewhereVersion      = "tapeshelf"
	ElsewhereLTFS         = "LTFS"
	ElsewhereSent         = "Sent to it"
	ElsewhereNothingSent  = "nothing yet"
	ElsewhereNoDrive      = "It has no tape drive that tapeshelf can use."
	ElsewhereSaysDrives   = "It is saying which drives it has."
	ElsewherePlain        = "Without a TLS address, everybody in your network can read the token and the files. That is all right in a home network."

	ElsewhereSpool        = "Spool"
	ElsewhereSpoolIs      = "files wait on the disk of the computer for the tape"
	ElsewhereSpoolSize    = "Size"
	ElsewhereSpoolWaiting = "Waiting now"
	ElsewhereSpoolStarts  = "The tape starts"
	ElsewhereDiskAlone    = "Disk, alone"
	ElsewhereDiskBoth     = "Disk, while files arrive"
	ElsewhereNoSpool      = "No spool"
	ElsewhereNoSpoolIs    = "The jobs write without it, through the memory and the buffer of tapeshelf."

	ElsewhereRefused      = "A computer was refused"
	ElsewhereConnect      = "Connect a computer with a drive"
	ElsewhereConnectIs    = "A drive in another computer, such as one that is on only for backups, connects through the network. That computer runs the same image with the command `tapeshelf drive-agent`, and opens no port."
	ElsewhereConnectToken = "In Settings › Access & API, make a new token that can “Connect a tape drive”. It is for one computer, and can do nothing else."
	ElsewhereConnectFile  = "On that computer, in the folder with `compose.agent.yml`, put it into a file that belongs to root. After the second line, paste the token, then press Enter and Ctrl+D:"
	ElsewhereConnectServe = "In `compose.agent.yml`, set the address of tapeshelf:"
	ElsewhereConnectProxy = "A reverse proxy has to pass on the upgrade of the connection; nginx needs three lines. docs/install.md, “A drive in another computer”, has them, and the rest: the disk for the spool, stop_grace_period, and no automatic sleep."
	ElsewhereMakeToken    = "Make a token"

	// The way of the files.
	ElsewhereNetwork       = "The network"
	ElsewhereNAS           = "The NAS"
	ElsewhereDisk          = "The disk of the spool"
	ElsewhereDrive         = "The drive"
	ElsewherePart          = "Part"
	ElsewhereSpeed         = "Speed"
	ElsewhereWhat          = "What it is"
	ElsewhereIsSlowest     = "the slowest part"
	ElsewhereNASAsFast     = "it gives the files as fast as the network takes them"
	ElsewhereNASGaps       = "with all its pauses"
	ElsewhereDiskBothIs    = "read for the tape while files arrive"
	ElsewhereDiskTurns     = "alone: it cannot read and write fast enough at once, so it takes turns"
	ElsewhereLittle        = "That is few: a larger spool would change little."
	ElsewhereMeasured      = "Only measured speeds count here. What is not measured yet is left out, and so is the advice."
	ElsewhereDriveRuns     = "Everything else is faster than the drive, so the tape does not wait for files."
	ElsewhereSpoolSet      = "The size is set on the computer with the drive: `TAPESHELF_AGENT_SPOOL_GB`."
	ElsewhereSpoolStartSet = "When the tape starts is a setting of tapeshelf, in “Writing to a tape” below."
)

// ElsewhereTokenFile stores the token. The agent has no right to read the files of others, so the file
// has to belong to root, as which it runs. docs/install.md has the same lines.
const ElsewhereTokenFile = `sudo mkdir -p secrets
sudo sh -c 'umask 077; cat > secrets/drive_token'`

// ElsewhereCompose are the lines of compose.agent.yml that each computer needs, with a made-up
// address. docs/install.md, "A drive in another computer", has the whole file.
const ElsewhereCompose = `    environment:
      TAPESHELF_AGENT_SERVER: https://tapes.example.org
      TAPESHELF_AGENT_TOKEN_FILE: /run/secrets/drive_token`

// ElsewhereWait is the title of the card, for n jobs.
func ElsewhereWait(n string, one bool) string {
	if one {
		return n + " waits. Switch on the computer with the drive."
	}
	return n + " wait. Switch on the computer with the drive."
}

// ElsewhereWhere says which computer it is, why it is not there, and about how long the jobs take, of
// which the last two may be "". why is ElsewhereAwaySince or ElsewhereAwayOff.
func ElsewhereWhere(computers, why, takes string) string {
	text := "The drive is in " + computers
	if why != "" {
		text += ", " + why
	}
	text += "."
	if takes != "" {
		text += " The jobs take " + takes + " once it is on."
	}
	return text
}

// ElsewhereAwaySince is a computer that is not connected, and nobody knows why.
func ElsewhereAwaySince(since string) string { return "which is not connected since " + since }

// ElsewhereAwayOff is a computer that tapeshelf has switched off. at is such as "at 23:40".
func ElsewhereAwayOff(at string) string { return "switched off by tapeshelf " + at }

// ElsewhereNotice is the title of the message.
func ElsewhereNotice(computers string) string { return "Switch on " + computers }

// ElsewhereSilent follows ElsewhereOffSince when the computer did not answer any more.
const ElsewhereSilent = "It was switched off, or has lost the network."

// ElsewhereVersionOf is the version of tapeshelf on the computer with the drive, next to the one of
// this tapeshelf. Either may be "".
func ElsewhereVersionOf(there, here string) string {
	switch {
	case there == "" || here == "":
		return there
	case there == here:
		return there + ", the same as here"
	}
	return there + ", here " + here
}

// ElsewhereOffSince is the card of a computer that is not connected. reason may be "".
func ElsewhereOffSince(since, reason string) string {
	if since == "" {
		return "Not connected since tapeshelf has started."
	}
	if reason == "" {
		return "Not connected since " + since + "."
	}
	return "Not connected since " + since + ", when the connection ended: " + reason + "."
}

// ElsewhereJobsWait says how many jobs wait for the drive of a computer that is not connected.
func ElsewhereJobsWait(n string, one bool) string {
	verb := " wait"
	if one {
		verb = " waits"
	}
	return n + verb + " for its drive. Switch the computer on. Everything that does not need a tape works meanwhile."
}

// ElsewhereNoJobs is the same without a job.
const ElsewhereNoJobs = "No job waits for its drive. Everything that does not need a tape works meanwhile."

// ElsewhereToken names the token of a computer.
func ElsewhereToken(name string) string { return ElsewhereComputer + " · token " + name }

// ElsewhereRate is how much was sent, and how fast.
func ElsewhereRate(bytes, rate string) string { return bytes + " at " + rate }

// ElsewhereBusyIs is a drive that still does what it was doing before the connection ended: work is
// a remote.Work. job is the number of the job that goes on afterwards, or "".
func ElsewhereBusyIs(work, job string) string {
	text := "The computer is connected. Its drive still " + ElsewhereWork(work) + ", from before the connection ended"
	if work == "write" { // and then it unmounts the tape
		text += ", and then gets its index"
	}
	text += ". After that it comes back by itself"
	if job != "" {
		text += ", and job #" + job + " goes on"
	}
	return text + "."
}

// ElsewhereWork is what a drive still does, see remote.Work.
func ElsewhereWork(work string) string {
	switch work {
	case "load":
		return "loads a tape"
	case "eject":
		return "ejects a tape"
	case "format":
		return "formats a tape"
	case "erase":
		return "erases a tape"
	case "chip":
		return "writes to the chip of a tape"
	case "write":
		return "writes what waited in its spool"
	case "unmount":
		return "writes the index of a tape"
	}
	return "works"
}

// ElsewhereWaitingFor is what waits in the spool, and for which tape.
func ElsewhereWaitingFor(bytes, tape string) string {
	if tape == "" {
		return bytes
	}
	return bytes + " for " + tape
}

// ElsewhereRefusedAt is when and from where a computer was refused, and with which token.
func ElsewhereRefusedAt(at, from, token string) string {
	text := at + ", from " + from
	if token != "" {
		text += ", with the token " + token
	}
	return text + ":"
}

// ElsewhereTo is the network to a computer.
func ElsewhereTo(computer string) string { return "to " + computer }

// ElsewhereDataSheet is where the speed of a drive comes from.
func ElsewhereDataSheet(generation string) string { return generation + ", from its data sheet" }

// ElsewhereBetween is the speed of a drive.
func ElsewhereBetween(slowest, fastest string) string { return slowest + " to " + fastest }

// ElsewhereAtLeast is the speed of the NAS when the network is slower.
func ElsewhereAtLeast(speed string) string { return "at least " + speed }

// ElsewhereSlowest says which part is the slowest, and what follows from it.
func ElsewhereSlowest(part string) string { return part + " is the slowest part." }

// ElsewhereArrive is the way when the files arrive slower than the drive can write.
func ElsewhereArrive(arrive, fastest string) string {
	return "Files arrive at " + arrive + ", and the drive writes up to " + fastest + ". So the tape writes what waits in the spool, stops when it is empty, and starts again when enough has come."
}

// ElsewhereDiskSlow is the way when the disk of the spool is slower than the files.
func ElsewhereDiskSlow(disk, fastest string) string {
	return "The disk of the spool gives the files at " + disk + ", and the drive writes up to " + fastest + "."
}

// ElsewhereFull is a full tape with the spool.
func ElsewhereFull(generation, took, stops, size string) string {
	if stops == "" {
		return "A full " + generation + " tape takes " + took + " and does not stop with this spool of " + size + "."
	}
	return "A full " + generation + " tape takes " + took + " and stops about " + stops + " with this spool of " + size + "."
}

// ElsewhereLarger is a spool that would help.
func ElsewhereLarger(size, stops string) string {
	return "With a spool of " + size + ", it would stop about " + stops + "."
}

// ElsewhereUseless is a disk that is too slow for the drive even alone.
func ElsewhereUseless(alone, slowest string) string {
	return "The disk of the spool gives at most " + alone + ", and the drive needs at least " + slowest + ". So the tape stops all the time; only a faster disk for the spool helps."
}

// ElsewhereStopped is how often the tape has stopped in the job that runs.
func ElsewhereStopped(job, times string) string {
	return "In job #" + job + ", the tape has stopped " + times + " so far."
}

// ElsewhereWaitsOn is the beginning of the line of a job that writes to a drive with a spool, and
// ElsewhereWaitsThere its end.
func ElsewhereWaitsOn(bytes, computer string) string { return bytes + " wait on " + computer }

const ElsewhereWaitsThere = "in the spool of the drive, and go to the tape from there. The bar counts what the tape has, with an index."

// ElsewhereEnded is a job whose drive has gone with its computer. at is such as "at 23:40", and
// both at and why may be "".
func ElsewhereEnded(computer, at, why string) string {
	text := "The connection to " + computer + " has ended"
	if at != "" {
		text += " " + at
	}
	if why != "" {
		text += ": " + why
	}
	return text + "."
}

// ElsewhereJobOff is a job that waits for the drive of a computer that tapeshelf has switched off. at
// is such as "at 23:40".
func ElsewhereJobOff(computer, at string) string {
	return computer + " was switched off by tapeshelf " + at + ". Switch it on, and the job goes on by itself."
}

// The part of the card of a computer that is about switching it off.
const (
	PowerOff          = "Switch off"
	PowerSwitchedOff  = "Switched off"
	PowerSwitching    = "Switching off"
	PowerSwitchingIs  = "Tapeshelf switches it off. Its drives begin nothing new."
	PowerAfter        = "Switch off when nothing has needed it for"
	PowerNever        = "never"
	PowerForAll       = "This is for every computer that allows it."
	PowerBusy         = "It stays on while its drive is busy."
	PowerScan         = "It stays on for a scan that runs or begins soon, because the scan can find files for a tape."
	PowerNumbers      = "Its computer is switched off, so the numbers are the last known ones."
	PowerNotAllowed   = "Tapeshelf cannot switch this computer off, because the settings there do not allow it."
	PowerNotAllowedTo = "How to allow it"
)

// PowerDocs is the part of docs/install.md about it.
const PowerDocs = "https://github.com/tapeshelf-org/tapeshelf/blob/main/docs/install.md#4-let-tapeshelf-switch-the-computer-off"

// PowerConfirm asks before a computer is switched off. jobs is such as "2 jobs", or "".
func PowerConfirm(computer, jobs string, one bool) string {
	text := "Switch " + computer + " off?\n\nTapeshelf cannot switch it on again: somebody has to do that at the computer. A tape in its drive stays in there."
	if jobs != "" {
		verb := " need its drive and wait"
		if one {
			verb = " needs its drive and waits"
		}
		text += "\n\n" + jobs + verb + " until it is on again."
	}
	return text
}

// PowerOffAt is a computer or a drive that tapeshelf has switched off. at is such as "at 23:40".
func PowerOffAt(at string) string { return PowerSwitchedOff + " by tapeshelf " + at + "." }

// PowerDriveOff is the same with what follows for the drive.
func PowerDriveOff(at string) string {
	return PowerOffAt(at) + " The drive comes back when its computer is on."
}

// PowerLeaves is when a computer is switched off by itself.
func PowerLeaves(at string) string {
	return "It is switched off " + at + " if nothing needs it until then."
}

// PowerJob is the job that keeps a computer on.
func PowerJob(job string) string { return "It stays on, because job #" + job + " needs it." }

// PowerRefused is why the computer has not let itself be switched off. reason is a sentence.
func PowerRefused(at, reason string) string {
	return "It was to be switched off " + at + " and stayed on: " + reason
}

// PowerFailed is a computer that is still on although it was asked to switch itself off. reason has
// one sentence or more.
func PowerFailed(at, reason string) string {
	return "It was to be switched off and is still on. Tapeshelf gave up " + at + ". " + reason
}

// PowerBroken is why it is not possible although the settings of the computer allow it.
func PowerBroken(reason string) string { return "Tapeshelf cannot switch it off now: " + reason + "." }

// ElsewhereAlone and ElsewhereGoesOn say what follows.
const (
	ElsewhereAlone  = "The computer goes on alone"
	ElsewhereGoesOn = "with what waited in its spool, up to the last place that tapeshelf knows. The job goes on by itself when the drive is back; what the tape did not get comes from the NAS again."
)

// ElsewhereJoin names several computers.
func ElsewhereJoin(names []string) string {
	switch len(names) {
	case 0:
		return ""
	case 1:
		return names[0]
	}
	return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
}
