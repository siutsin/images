# proton-mail-mcp Docker Image

Read-only MCP server for Proton Mail via Bridge IMAP on loopback.
Tools: `list_folders`, `search`, `get_message`,
`get_attachment_metadata`. INBOX only, EXAMINE and BODY.PEEK only,
plain text out inside an untrusted-data fence, capped results and
body size, no attachment download, no send path in code.

Env: `PROTON_ADDRESS`, `BRIDGE_PASSWORD`, `BRIDGE_TLS_FINGERPRINT`
(SHA-256 of the Bridge IMAP certificate), optional `IMAP_HOST`,
`IMAP_PORT`, `PORT`.

Tests: `python3 -m unittest` in this directory.
