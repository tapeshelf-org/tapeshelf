package copy

// The examples for compose.yml. docs/install.md shows each of them, word for word, and
// compose.yml in the repository has the same lines. TestComposeExamples compares the three.
//
// Those that are a part of the file have its indentation, so that they can be pasted below
// "tapeshelf:".
const (
	// SetupCompose is a whole file that works as it is.
	SetupCompose = `services:
  tapeshelf:
    image: tapeshelf/tapeshelf
    pull_policy: never  # you build the image yourself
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
      TZ: Europe/Berlin  # your time zone
      # TAPESHELF_DRIVE_DEVICE: auto  # finds the tape drive`

	// DrivesCompose lets a drive appear by itself.
	DrivesCompose = `    volumes:
      - /dev:/dev
    device_cgroup_rules:
      - "c 9:* rmw"     # st / nst tape devices
      - "c 21:* rmw"    # sg, for LTFS and drive logs
    environment:
      TAPESHELF_DRIVE_DEVICE: auto`

	// SettingsAccessCompose has the variables about the sign-in, with a made-up address.
	SettingsAccessCompose = `    environment:
      TAPESHELF_TRUSTED_PROXY: 172.20.0.5    # the proxy, and nothing else
      TAPESHELF_USER_HEADER: Remote-User
      TAPESHELF_PROXY_ONLY: "true"`

	// SettingsNotifyCompose has all variables about notifications, with made-up values.
	SettingsNotifyCompose = `    environment:
      TAPESHELF_NTFY_URL: https://ntfy.sh/my-topic
      TAPESHELF_NTFY_TOKEN_FILE: /run/secrets/ntfy_token    # self-hosted ntfy with auth
      TAPESHELF_SMTP_URL: smtps://me@smtp.example.org:465
      TAPESHELF_SMTP_PASSWORD_FILE: /run/secrets/smtp_password
      TAPESHELF_MAIL_TO: you@example.org
      TAPESHELF_NOTIFY_URLS_FILE: /run/secrets/notify_urls  # gotify:// and others
      TAPESHELF_QUIET_FROM: "23:00"
      TAPESHELF_QUIET_TO: "07:00"
      TAPESHELF_WEEKLY_SUMMARY: "true"`
)
