# proton-bridge Docker Image

Headless [Proton Mail Bridge](https://github.com/ProtonMail/proton-bridge)
built from pinned upstream source with `make build-nogui`. No GUI, no
self-update. Proton only releases Linux packages for amd64, so the arm64
image is our own build.

State lives under `HOME` (`/data`): Bridge config, cache, the `pass`
store and the GPG home. Mount a persistent volume there, writable by
user 1000, which the image runs as. The entrypoint creates a
passphrase-free GPG key and `pass` store on first start. That is the
tradeoff for unattended start: no passphrase prompt, so the volume
alone can unlock the mailbox. Protect it like the mailbox, including
in backups.

`setup-only` as first argument runs the same setup, then execs the
rest without starting Bridge, for the interactive login pod:

```bash
setup-only sleep infinity
```

First login is interactive and done by the account owner:

```bash
bridge --cli
```

After login, run with `--noninteractive`. IMAP (1143) and SMTP (1025)
listen on loopback only. Never expose them.

## Licence

GPL-3.0, as upstream. Bridge runs unmodified.
