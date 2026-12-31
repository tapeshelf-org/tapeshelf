# Release a version

The steps in their order, for a person or an agent. Only the owner decides that a version comes out, changes settings on GitHub and makes something public. An agent prepares the rest and asks before each push.

| Version | What it is |
| --- | --- |
| `v1.0.0-rc1` | the release candidate. Its image is public, and exactly this version goes through the [checklist for the real drive](release-checklist.md). If a fault has to be corrected, the next one is `v1.0.0-rc2` |
| `v1.0.0` | the first release, together with the site tapeshelf.org |
| later ones | `v1.0.1` corrects something, `v1.1.0` brings something new |

What the number promises: from 1.0.0 on, an upgrade keeps the database, scripts for `/api/v1` go on working ([api.md](api.md#versioning-and-v1-boundaries)), and the tape format has its own version ([tape-format.md](tape-format.md)). A release candidate promises none of that yet.

## Once, before the first version

The owner does these. The commands need `gh` with the rights of an owner; the same settings are on GitHub in the repository under Settings.

1. **Private reports of security problems**, to which [SECURITY.md](../SECURITY.md) and the form for a new issue send people. Afterwards, "Report a vulnerability" must be on the page [Security](https://github.com/tapeshelf-org/tapeshelf/security) for somebody who is signed in and is not you.

   ```bash
   gh api -X PUT repos/tapeshelf-org/tapeshelf/private-vulnerability-reporting
   ```

2. **Watching for problems.** Recommended: Dependabot alerts, and secret scanning with push protection.

   ```bash
   gh api -X PUT repos/tapeshelf-org/tapeshelf/vulnerability-alerts
   gh api -X PATCH repos/tapeshelf-org/tapeshelf \
     -F 'security_and_analysis[secret_scanning][status]=enabled' \
     -F 'security_and_analysis[secret_scanning_push_protection][status]=enabled'
   ```

3. **Rules for branches and tags.** Recommended, under Rules › Rulesets: nobody deletes `main` or pushes to it by force, and only the owner may delete a tag `v*`.
4. **The package**: "Before the first version" in [The steps to publish](dependencies.md#the-steps-to-publish).

## For each version

1. **Everything is green.** The newest run on main, with the job `image`. Also `make test-extended` by hand on the owner's computer, because GitHub does not run it.
2. **The databases.** If there is a new migration since the last release, write what this version leaves in a data directory, and commit it:

   ```bash
   git fetch --tags
   make released-databases VERSION=v1.0.0
   ```

   Later versions must open these and keep every row. Those of v1.0.0 are here already and may be written again until that version has its tag. From then on they never change, and neither does a migration that is in them. A release candidate has none of its own. "Databases of a release" in [AGENTS.md](../AGENTS.md#databases-of-a-release) says how the test works.
3. **The release notes.** In [CHANGELOG.md](../CHANGELOG.md), complete the section of the version, for people who use tapeshelf, and put the date in place of "to come". Say what somebody has to do for the upgrade. Then read the whole text of the GitHub release, with the list of changes below that section:

   ```bash
   make release-notes VERSION=v1.0.0-rc2
   ```

   The list comes from the first lines of the commits, `feat`, `fix` and `perf`, since the version before. For a release candidate, that is the newest version before it. For a release, it is the release before it, or the first candidate if there was none, because most people come from there and have read no notes of a candidate. So 1.0.0 lists everything since 1.0.0-rc1.
4. **The version in the files that name the image.** Not for the first version, which comes in step 9: "For each later version" in [The steps to publish](dependencies.md#the-steps-to-publish).
5. **Commit, push to main, and wait until the run is green.**
6. **Tag it, and watch the run**: "For each version" in [The steps to publish](dependencies.md#the-steps-to-publish). GitHub builds and tests the image, and publishes it with its sources. It also makes the GitHub release. Go on when `github-release` is green.
7. **Try the image** as a user would: pull it, start it with an empty data folder, and look at the version in `docker compose logs`. From 1.0.1 on, also upgrade an installation of the version before with [Upgrade, and go back](install.md#upgrade-and-go-back).
8. **Read the GitHub release** on the page [Releases](https://github.com/tapeshelf-org/tapeshelf/releases). The run has made it, with the section of the changelog on top and the list of changes below, and as a pre-release if it is a candidate. What is left by hand: correct a line that nobody understands, or remove one that only matters to us, with "Edit" there. The run never changes a release that exists, also not when it is repeated.

9. **After the first version**, change the files from "build it" to "pull it": the table in [The steps to publish](dependencies.md#the-steps-to-publish).
10. **The demo**, if it should have this version: [Update it](public-demo.md#update-it), from a clean checkout of the tag.
11. **The site**, not for a release candidate: "A release" in the README of [its repository](https://github.com/tapeshelf-org/tapeshelf-org.github.io). It shows the docs and the pictures of the tag.

## Only for 1.0.0

**Before its tag:**

1. Every line of the [checklist](release-checklist.md) has a result from the last release candidate, and the owner has signed it. If the program has changed since that candidate, make another one, and repeat the lines that the change can affect.
2. `make hardware-comments` prints `none`: each number and sentence for users that waited for the real drive is corrected or confirmed. Then `test/userdocs` must fail on such a comment ([AGENTS.md](../AGENTS.md#docs-for-users)).
3. `README.md` here and in [exporters](https://github.com/tapeshelf-org/exporters) loses the comment and the sentence about the private preview.
4. Run `make released-databases VERSION=v1.0.0` for the last time, if there is a new migration.

**After its image is there**, on the same day:

1. Update the demo and the site as above.
2. The owner makes the repository of the site public and switches on GitHub Pages with the domain `tapeshelf.org`: first verify the domain for the organisation, then set the DNS records, then enforce HTTPS, with `www` as a redirect. Read the history of that repository for secrets and private data before.
3. Look at https://tapeshelf.org on a phone and on a computer, and check its links, also those to GitHub.
4. Put the address of the site into `README.md` and into the description of the repositories.

## If something fails

| What | What to do |
| --- | --- |
| The run is red before the image was pushed | Nothing is public. If it was only bad luck, press "Re-run failed jobs". Otherwise correct it on main, and take the next number, or delete the tag and make it again |
| `notes` is red | Nothing is public. Usually CHANGELOG.md has no finished section for the version. Correct it on main, delete the tag and make it again |
| `github-release` is red | The image is public, and only the GitHub release is missing. Press "Re-run failed jobs". If that does not help, `make release-notes VERSION=v1.0.0 > /tmp/notes.md` in a clean checkout of the tag, and then `gh release create v1.0.0 --verify-tag --title "tapeshelf 1.0.0" --notes-file /tmp/notes.md`, with `--prerelease` for a candidate |
| `release` fails after the image was pushed | The version is used up. Correct it and take the next number |
| `published` is red | Read its message. After the first version it usually means that the package is private; the message says what to click |
| The image is public, and a fault is found | Never overwrite or delete a version. Write the fault at the top of its GitHub release, and release a corrected one. If it can damage tapes or the catalog, also name the version before as the one to use |
| The demo or the site is wrong | Deploy the older commit again ([Update it](public-demo.md#update-it)), or revert the commit of the site |

**To go back**, a user needs the copy of the database from before the upgrade, because an older version does not open the database of a newer one: [Upgrade, and go back](install.md#upgrade-and-go-back). So never tell anybody only to take the older image.
