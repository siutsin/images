#!/bin/sh
set -eu
mkdir -p "$HOME/.gnupg" "$HOME/.config" "$HOME/.cache" "$HOME/.local/share"
chmod 700 "$HOME/.gnupg"
export GNUPGHOME="$HOME/.gnupg"
if [ ! -f "$HOME/.password-store/.gpg-id" ]; then
  key=$(gpg --list-keys --with-colons | awk -F: '/^pub:/ {print $5; exit}')
  if [ -z "$key" ]; then
    gpg --batch --pinentry-mode loopback --passphrase '' \
      --quick-generate-key 'proton-bridge' default default never
    key=$(gpg --list-keys --with-colons | awk -F: '/^pub:/ {print $5; exit}')
  fi
  pass init "$key"
fi
if [ "${1:-}" = "setup-only" ]; then
  shift
  exec "$@"
fi
exec bridge "$@"
