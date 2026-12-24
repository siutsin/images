# proton-mail-mcp Docker Image

MCP server for Proton Mail via Bridge on loopback. It is read-only
unless `WRITE` or `SEND_TO` is set. Mail text comes back as plain text
inside an untrusted-data fence, with capped results and sizes.

| Enabled by   | Tools                                                                                                |
|--------------|------------------------------------------------------------------------------------------------------|
| Always       | `list_folders`, `search`, `get_message`, `get_attachment_metadata`, `get_attachment`                 |
| `WRITE=true` | `mark_messages`, `move_messages`, `label_messages`, `create_folder`, `rename_folder`, `create_draft` |
| `SEND_TO`    | `send_message`                                                                                       |

Required env: `PROTON_ADDRESS`, `BRIDGE_PASSWORD` and
`BRIDGE_TLS_FINGERPRINT` (SHA-256 of the Bridge certificate, which IMAP
and SMTP share).

Optional env:

- `WRITE`: `true` turns on the organise and draft tools.
- `SEND_TO`: comma list of allowed recipients. An entry is an address, an
  `@domain` or `*`. If one recipient is not allowed, nothing is sent. A bad
  entry stops the server at start.
- `FROM_NAME`: display name of the sender.
- `PORT` and `BIND_ADDR`: see below.

Mail can hold instructions for the agent that reads it. With
`SEND_TO=*`, such a mail can make the agent send your mail to anyone, so
list only recipients that you trust.

The server has no auth of its own and binds loopback (`127.0.0.1`) by
default. Set `BIND_ADDR=0.0.0.0` only behind a gated route, such as an
authenticated gateway. Never expose the port directly. Anyone who can
reach it can use all enabled tools.

No tool deletes mail for good. To delete, move the message to Trash.
Bridge deletes a message when it leaves its last folder, so the server
refuses moves that can cause this, for example from All Mail or a label.

Limits: 30 calls a minute, 20 sent messages and 200 moved messages an
hour, 3 MiB for each downloaded attachment, 4 MiB for each request and
5 MiB for a forwarded message. Message ids stop working when the server
restarts or the message moves.

Bridge is fixed to `127.0.0.1`, IMAP on 1143 and SMTP on 1025. Both use
STARTTLS, and the certificate is checked before the password is sent.
`/healthz` always returns 200 with cached IMAP state in its body,
refreshed in the background once a minute. `/readyz`
returns 503 until IMAP login works.

Written in Go on a distroless base. The only module is
`golang.org/x/text`, which decodes Chinese, Japanese and other legacy
charsets. An unknown charset, such as UTF-7 or ISO-2022-KR, shows an
`[unsupported charset x]` note in the body.

Bridge only matches raw message bytes, so a query with non-ASCII text
is matched here instead, against the decoded text of the newest 2000
messages in the date window. It reads the first 512 KiB of each one. The
`from`, `to` and `subject` terms are matched here too.

An ASCII query goes to Bridge. It misses text that a line break splits in
the source, which is more likely for phrases and long numbers in Chinese
or Japanese mail.

Checks: `make lint-go test-go` in the repository root.
