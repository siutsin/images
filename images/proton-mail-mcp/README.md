# proton-mail-mcp Docker Image

Read-only MCP server for Proton Mail via Bridge IMAP on loopback.
Tools: `list_folders`, `search`, `get_message`,
`get_attachment_metadata`. INBOX only, EXAMINE and BODY.PEEK only,
plain text out inside an untrusted-data fence, capped results and
body size, no attachment download, no send path in code.

Env: `PROTON_ADDRESS`, `BRIDGE_PASSWORD`, `BRIDGE_TLS_FINGERPRINT`
(SHA-256 of the Bridge IMAP certificate), optional `PORT`.
IMAP is fixed to Bridge on `127.0.0.1:1143`.
`/healthz` always returns 200 with cached IMAP state in its body,
refreshed in the background once a minute. `/readyz`
returns 503 until IMAP login works. Bridge IMAP is STARTTLS on
1143, certificate pinned by fingerprint before login.

Written in Go on a distroless base. The only module is
`golang.org/x/text`, which decodes Chinese, Japanese and other legacy
charsets. A query with non-ASCII text matches the decoded text of the
newest 2000 messages in the date window, because Bridge only matches
raw message bytes. An unknown charset shows an `[unsupported charset x]` note
in the body.

Checks: `make lint-go test-go` in the repository root.
