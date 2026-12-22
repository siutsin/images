# proton-mail-mcp Docker Image

Read-only MCP server for Proton Mail via Bridge IMAP on loopback.
Tools: `list_folders`, `search`, `get_message`,
`get_attachment_metadata`. INBOX only, EXAMINE and BODY.PEEK only,
plain text out inside an untrusted-data fence, capped results and
body size, no attachment download, no send path in code.

Env: `PROTON_ADDRESS`, `BRIDGE_PASSWORD`, `BRIDGE_TLS_FINGERPRINT`
(SHA-256 of the Bridge IMAP certificate), optional `PORT` and
`BIND_ADDR`. The server has no auth of its own and binds loopback
(`127.0.0.1`) by default. Set `BIND_ADDR=0.0.0.0` only behind a
gated route, such as an authenticated gateway. Never expose the
port directly. Anyone who can reach it can read mail.
IMAP is fixed to Bridge on `127.0.0.1:1143`.
`/healthz` always returns 200 with cached IMAP state in its body,
refreshed in the background once a minute. `/readyz`
returns 503 until IMAP login works. Bridge IMAP is STARTTLS on
1143, certificate pinned by fingerprint before login.

Written in Go on a distroless base. The only module is
`golang.org/x/text`, which decodes Chinese, Japanese and other legacy
charsets. An unknown charset, such as UTF-7 or ISO-2022-KR, shows an
`[unsupported charset x]` note in the body.

Bridge only matches raw message bytes, so a query with non-ASCII text
is matched here instead, against the decoded text of the newest 2000
messages in the date window. It reads the first 512 KiB of each one.

Checks: `make lint-go test-go` in the repository root.
