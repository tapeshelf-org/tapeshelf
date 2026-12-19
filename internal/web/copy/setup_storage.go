package copy

import (
	"strings"

	"github.com/mikolajmikolajczyk/tapeshelf/internal/storage"
)

// The second step of the setup. What an advice means is in storage.go.
const (
	// The path of the storage folder is between the two.
	SetupStorageIntro    = "tapeshelf runs in a container and sees only what you mount into it. Put everything you might archive under"
	SetupStorageIntroEnd = "For each mount we check where it really comes from, how fast it reads and whether it can be frozen while a tape is written."
	SetupStorageRoot     = "/storage"
	SetupStorageNext     = "Next: scan your data"

	SetupMounts       = "Mounts under /storage"
	SetupMountsRead   = "the speed comes from a read test of up to 20 s each"
	SetupMountsAgain  = "Check again"
	SetupMountsBusy   = "Checking…"
	SetupMountsNone   = "Nothing is mounted under /storage"
	SetupMountsNoneIs = "So there is nothing to archive yet. Add a line for each folder to compose.yml, as in the example on this page, and start the container again."

	SetupMountFolder = "Folder"
	SetupMountType   = "Type"
	SetupMountFrom   = "Comes from"
	SetupMountAccess = "Access"
	SetupMountSpeed  = "Read speed"
	SetupMountFreeze = "Frozen while writing"

	SetupMountReadOnly = "read-only"
	SetupMountWritable = "writable"
	SetupMountNoAnswer = "does not answer"

	SetupMountNotMeasured = "not measured"
	SetupMountWaiting     = "waits for its turn"
	SetupMountMeasuring   = "measuring…"
	SetupMountTooLittle   = "too little data to tell"
	SetupMountFailed      = "could not be read"
	SetupMountUnknown     = "–"

	SetupMountChecked = "No · checks for changes"
	SetupMountStaged  = "No · copied to staging first"
)

// SetupMountKind is the kind of a mount, in a pill.
func SetupMountKind(kind storage.Kind) string {
	switch kind {
	case storage.Network:
		return "Network"
	case storage.Cloud:
		return "Cloud"
	}
	return "Local"
}

// SetupMountsOf counts the mounts of a kind: "4 network".
func SetupMountsOf(n string, kind storage.Kind) string { return n + " " + string(kind) }
func SetupMountsFound(n string) string                 { return n + " found" }

func SetupMountSubvolume(name string) string { return "subvol " + name }
func SetupMountSnapshot(filesystem string) string {
	return filesystem + " snapshot"
}
func SetupMountSpeedOf(folder string) string { return "Read speed of " + folder }

// SetupMountsStatus is read out by screen readers.
const (
	SetupMountsChecking = "The speeds are being measured."
	SetupMountsChecked  = "The mounts have been checked."
)

// What the mounts mean.
const (
	SetupAdvice        = "What this means"
	SetupAdviceFine    = "Nothing to do here: every folder is read-only and fast enough."
	SetupAdviceWait    = "tapeshelf can say more when the speeds are measured."
	SetupAdviceNone    = "As soon as something is mounted, tapeshelf says here how well it suits a tape drive."
	SetupAdviceLost    = "does not answer"
	SetupAdviceLostAll = "do not answer"
	SetupAdviceLostHow = "The container has the mount, but nothing comes back from it. Check the NAS and the mount on the host, then check again. The other folders are not affected."
	SetupAdviceBroken  = "could not be read"
	SetupAdviceBrokenH = "The test of the speed found files, but reading them failed. Check the disk and the network, and whether the container may read the files."
)

// SetupFolders joins the names of folders, or counts them.
func SetupFoldersOf(n string, kind storage.Kind) string {
	if kind == "" {
		return n + " folders"
	}
	return n + " " + string(kind) + " folders"
}

// SetupSpeedBetween has the unit once, if it is the same.
func SetupSpeedBetween(least, most string) string {
	if i := strings.LastIndex(least, " "); i >= 0 && strings.HasSuffix(most, least[i:]) {
		least = least[:i]
	}
	return least + " to " + most
}

// SetupAdviceTape compares the time for a full tape with the one at the speed of the drive.
func SetupAdviceTape(slow, fast string) string {
	return "A full tape takes " + slow + " then, and " + fast + " at the speed of the drive."
}

// tapeshelf's own folders, and the drive.
const (
	SetupOwn          = "tapeshelf's own folders"
	SetupOwnData      = "catalog and settings"
	SetupOwnStaging   = "room to copy tapes and slow sources"
	SetupOwnDrive     = "tape drive"
	SetupOwnDataBack  = "Back it up with the rest of your NAS; a copy is also written to every tape."
	SetupOwnPassed    = "passed into the container."
	SetupOwnSimulated = "a simulated drive for development."
	SetupOwnNoDrive   = "No tape drive"
	SetupOwnNoDriveIs = "None is connected, or the container does not see it."
	SetupOwnCheck     = "Check the drive"

	SetupOwnMissing   = "This folder does not exist."
	SetupOwnLost      = "It does not answer."
	SetupOwnReadOnly  = "It is read-only, but tapeshelf has to write there."
	SetupOwnAddLine   = "Add it to the volumes in compose.yml, as in the example."
	SetupOwnNoStaging = "Slow sources are then written directly, and the tape stops more often."
)

// SetupOwnFree has the kind of the disk and how much is free.
func SetupOwnFree(kind storage.Kind, free string) string {
	on := "Local disk"
	switch kind {
	case storage.Network:
		on = "Network share"
	case storage.Cloud:
		on = "Cloud"
	}
	return on + ", " + free + " free."
}

func SetupOwnEnough(generation, capacity string) string {
	return "Enough for one full " + generation + " tape (" + capacity + ")."
}

// How to mount a folder.
const (
	SetupMissing = "Missing a folder?"
	// The path of the storage folder is between the two.
	SetupMissingHow    = "Mount it under"
	SetupMissingHowEnd = "in your compose.yml and start the container again. Network shares are mounted on the host first (fstab or autofs), then passed in like any folder."
	SetupMissingWhole  = "This is a whole compose.yml. Change the paths on the left. If you have one already, take only the lines under volumes that you need."
	// An option of a mount is between the two.
	SetupMissingLater    = "Mounts added on the host while tapeshelf runs show up only after a restart, unless you pass in the folder that they are in, and its line ends with"
	SetupMissingLaterOpt = ":ro,rslave"
)

// SetupCompose is an example that works as it is. A test compares it with compose.yml.
const SetupCompose = `services:
  tapeshelf:
    image: tapeshelf/tapeshelf
    restart: unless-stopped
    ports:
      - "8420:8420"
    stop_grace_period: 10m  # for the index of a tape
    cap_drop: [ALL]
    cap_add: [SYS_ADMIN, DAC_OVERRIDE, CHOWN, FOWNER]
    security_opt:
      - apparmor:unconfined  # to mount tapes
    devices:
      - /dev/fuse
    device_cgroup_rules:
      - "c 9:* rmw"   # tape drives
      - "c 21:* rmw"  # sg, drive logs
    volumes:
      - /dev:/dev
      - /srv/tapeshelf/data:/data
      - /srv/tapeshelf/staging:/staging
      - /mnt/nas/photos:/storage/photos:ro
      - /mnt/nas/projects:/storage/projects:ro
      # add more under /storage/…
    environment:
      TZ: Europe/Warsaw  # your time zone
      # more: Settings › Notifications`
