# Security

## Which versions get fixes

| Version | Fixes |
| --- | --- |
| the newest release | yes, as a new version |
| the newest release candidate, until the release is out | yes, in the next one |
| everything older | no: upgrade |

## tapeshelf has no sign-in of its own

Everybody who can reach its port can do everything, also erase tapes. This is on purpose: a reverse proxy asks for the password. Never open the port to the internet, and set up the proxy as [Sign-in through a reverse proxy](docs/install.md#sign-in-through-a-reverse-proxy) says. The container also has far-reaching rights on the NAS: [What the container may do](docs/install.md#what-the-container-may-do).

## Report a problem

**Not in a public issue.** Use [Report a vulnerability](https://github.com/tapeshelf-org/tapeshelf/security/advisories/new) on GitHub, which only the maintainer can read. Say which version it is, what somebody can do and how, and what they need for it. Leave out passwords, tokens and private data.

One person maintains tapeshelf in their spare time, so there is no promised time for an answer. Serious problems come first. A fix is published with a note that says who is affected, and names you if you like.

**What counts**, for example:

- getting past the proxy or the scopes of a token, such as a forged `Remote-User` that is believed, or a token that can do more than it should;
- another website that makes your browser do something in tapeshelf;
- a file name, a tape, a picture, an exporter or a drive in another computer that runs code, or reads or writes outside the folders that it was given;
- a secret or a private address in the log, in a backup, on a tape or in an answer;
- something that makes tapeshelf erase or overwrite a tape without the confirmation.

**What does not:** that there is no sign-in without a proxy, that tapes are not encrypted, or the rights of the container that the docs describe. A fault in LTFS, FFmpeg or another program in the image belongs to its project; tell us too if tapeshelf makes it reachable.
