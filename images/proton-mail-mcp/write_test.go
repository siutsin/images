package main

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/mail"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// newWriteServer turns on every tool.
func newWriteServer(t *testing.T) (*server, *fakeBridge, func() string) {
	s, b, audit := newTestServer(t)
	s.cfg.write, s.cfg.sendTo, s.cfg.fromName = true, []string{"@example.com", "one@friend.test"}, "名 A"
	s.list, s.tools = s.enabledTools()
	return s, b, audit.String
}

func strs(values ...string) []any {
	out := make([]any, len(values))
	for i, v := range values {
		out[i] = v
	}
	return out
}

func TestToolListMatchesTools(t *testing.T) {
	s, _, _ := newWriteServer(t)
	var list []struct {
		Name        string `json:"name"`
		InputSchema struct {
			Properties map[string]any `json:"properties"`
			Required   []string       `json:"required"`
		} `json:"inputSchema"`
	}
	if err := json.Unmarshal(s.list, &list); err != nil {
		t.Fatal(err)
	}
	if len(list) != 12 || len(s.tools) != 12 {
		t.Errorf("got %d listed, %d callable", len(list), len(s.tools))
	}
	for _, tool := range list {
		if s.tools[tool.Name] == nil {
			t.Errorf("%s has no code", tool.Name)
		}
		for _, name := range tool.InputSchema.Required {
			if tool.InputSchema.Properties[name] == nil {
				t.Errorf("%s requires unknown %s", tool.Name, name)
			}
		}
	}
	s.cfg.sendTo = nil
	if _, tools := s.enabledTools(); tools["send_message"] != nil || tools["create_draft"] == nil {
		t.Error("WRITE alone must not send")
	}
}

func TestOrganise(t *testing.T) {
	const label = "Labels/重要"
	in := func(folder string) func(*server) []any {
		return func(s *server) []any { return strs(s.makeID(reference{7, 5, folder})) }
	}
	for name, tc := range map[string]struct {
		tool string
		ids  func(*server) []any
		args arguments
		want []string // Commands after the ids are checked.
	}{
		"mark": {"mark_messages", in(inbox), arguments{"read": false, "starred": "true"},
			[]string{`UID STORE 7 -FLAGS.SILENT (\Seen)`, `UID STORE 7 +FLAGS.SILENT (\Flagged)`}},
		"move": {"move_messages", in("Sent"), arguments{"folder": "Folders/旅行"}, []string{`UID MOVE 7 "Folders/&ZcWITA-"`}},
		"trash": {"move_messages", in(inbox), arguments{"folder": trash}, []string{
			"UID FETCH 7 (RFC822.SIZE FLAGS BODY.PEEK" + internalPeek + ")", `EXAMINE "Trash"`, "UID SEARCH LARGER 699 SMALLER 701",
			"UID FETCH 7 (RFC822.SIZE FLAGS BODY.PEEK" + internalPeek + ")", `SELECT "INBOX"`, "UID FETCH 7 (FLAGS)", `UID MOVE 7 "Trash"`}},
		"add label": {"label_messages", in(inbox), arguments{"label": label}, []string{`UID COPY 7 "Labels/&kc2JgQ-"`}},
		"remove label": {"label_messages", in(label), arguments{"label": label, "remove": true},
			[]string{`UID STORE 7 +FLAGS.SILENT (\Deleted)`, "UID EXPUNGE 7"}},
	} {
		t.Run(name, func(t *testing.T) {
			s, b, audit := newWriteServer(t)
			tc.args["ids"] = tc.ids(s)
			if text, isErr := call(t, s, tc.tool, tc.args); isErr {
				t.Fatalf("%s\n%s", text, audit())
			}
			sent := b.sent()
			if !strings.HasPrefix(sent[2], "SELECT ") {
				t.Errorf("opened with %q", sent[2])
			}
			if got := sent[4 : len(sent)-1]; sent[3] != "UID FETCH 7 (FLAGS)" || !slices.Equal(got, tc.want) {
				t.Errorf("got %q, want %q", sent[3:], tc.want)
			}
		})
	}
}

func TestRefusedChanges(t *testing.T) {
	move := func(from, to string) (string, func(*server) arguments) {
		return "move_messages", func(s *server) arguments {
			return arguments{"ids": strs(s.makeID(reference{7, 5, from})), "folder": to}
		}
	}
	type refusal struct {
		tool string
		args func(*server) arguments
		set  func(*fakeBridge)
		want string
	}
	cases := map[string]refusal{}
	for _, pair := range [][3]string{
		{"All Mail", trash, "search the message in its own folder first"},
		{"Starred", trash, "search the message in its own folder first"},
		{"Scheduled", trash, "search the message in its own folder first"},
		{"Labels/a", trash, "search the message in its own folder first"},
		{trash, trash, "already in that folder"},
		{"Folders/A", "Folders/a", "already in that folder"},
		{inbox, "inbox", "already in that folder"},
		{drafts, "Archive", "does not allow"},
		{"Sent", inbox, "does not allow"},
		{inbox, "trash", "destination must be"},
		{inbox, "All Mail", "destination must be"},
		{inbox, "Labels/a", "destination must be"},
		{inbox, "Folders/", "destination must be"},
		{inbox, "Folders/a//b", "destination must be"},
		{inbox, "", "destination must be"},
	} {
		tool, args := move(pair[0], pair[1])
		cases[pair[0]+" to "+pair[1]] = refusal{tool, args, nil, pair[2]}
	}
	tool, toTrash := move(inbox, trash)
	cases["already in Trash"] = refusal{tool, toTrash, func(b *fakeBridge) { b.trash = "seven" }, "already in Trash"}
	cases["no internal id"] = refusal{tool, toTrash, func(b *fakeBridge) { b.noID = true }, "Bridge gave no id"}
	cases["one of two without an internal id"] = refusal{tool, func(s *server) arguments {
		return arguments{"ids": strs(inboxID(s, 7), inboxID(s, 8)), "folder": trash}
	}, nil, "Bridge gave no id"}
	cases["uid gone after the Trash check"] = refusal{tool, toTrash, func(b *fakeBridge) {
		b.hook = func(command string) {
			if command == `EXAMINE "Trash"` {
				b.uids = "8"
			}
		}
	}, "message moved, search again"}
	cases["too many ids"] = refusal{"mark_messages", func(s *server) arguments {
		return arguments{"read": true, "ids": slices.Repeat(strs(inboxID(s, 7)), maxIDs+1)}
	}, nil, "at most 50"}
	cases["uid gone"] = refusal{tool, toTrash, func(b *fakeBridge) { b.uids = "8" }, "message moved, search again"}
	cases["folder recreated"] = refusal{tool, toTrash, func(b *fakeBridge) { b.validity = 6 }, "message moved, search again"}
	cases["two folders"] = refusal{"mark_messages", func(s *server) arguments {
		return arguments{"read": true, "ids": strs(inboxID(s, 7), s.makeID(reference{8, 5, "Sent"}))}
	}, nil, "one folder at a time"}
	for tool, args := range map[string]arguments{
		"move_messages": {"folder": trash}, "label_messages": {"label": "Labels/a", "remove": true}, "mark_messages": {"read": true},
	} {
		args["ids"] = "old.id"
		cases["old id: "+tool] = refusal{tool, func(*server) arguments { return args }, nil, "id not valid, search again"}
	}
	cases["no change"] = refusal{"mark_messages", func(s *server) arguments { return arguments{"ids": strs(inboxID(s, 7))} }, nil, "invalid request"}
	cases["unlabel from inbox"] = refusal{"label_messages", func(s *server) arguments {
		return arguments{"ids": strs(inboxID(s, 7)), "label": "Labels/a", "remove": true}
	}, nil, "use ids from a search in that label"}
	cases["label is a folder"] = refusal{"label_messages", func(s *server) arguments {
		return arguments{"ids": strs(inboxID(s, 7)), "label": trash}
	}, nil, "must be under Labels/"}
	cases["system folder"] = refusal{"rename_folder", func(*server) arguments {
		return arguments{"name": trash, "new_name": "Folders/a"}
	}, nil, "a folder cannot become a label"}
	cases["newline in name"] = refusal{"create_folder", func(*server) arguments {
		return arguments{"name": "Folders/a\r\nx LOGOUT"}
	}, nil, "must be under Folders/ or Labels/"}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			s, b, _ := newWriteServer(t)
			if tc.set != nil {
				tc.set(b)
			}
			text, isErr := call(t, s, tc.tool, tc.args(s))
			if !isErr {
				t.Error("want an error")
			}
			mustContain(t, text, tc.want)
			if sent := strings.Join(b.sent(), "\n"); regexp.MustCompile("STORE|MOVE|COPY|EXPUNGE|CREATE|RENAME").MatchString(sent) {
				t.Errorf("sent %s", sent)
			}
		})
	}
}

func TestFolders(t *testing.T) {
	s, b, audit := newWriteServer(t)
	text, _ := call(t, s, "list_folders", nil)
	mustContain(t, text, "UNTRUSTED", "INBOX | 12 messages | 3 unread", "Folders/日本 | 12 messages")
	if strings.Contains(text, "\nFolders |") {
		t.Error("lists a folder that cannot hold mail")
	}
	call(t, s, "create_folder", arguments{"name": "Folders/A & 😀"})
	call(t, s, "rename_folder", arguments{"name": "Labels/a", "new_name": `Labels/"b`})
	mustContain(t, strings.Join(b.sent(), "\n"), `CREATE "Folders/A &- &2D3eAA-"`, `RENAME "Labels/a" "Labels/\"b"`)
	if strings.Contains(audit(), "Labels/") {
		t.Error("audit log holds a folder name")
	}
	for _, name := range []string{"a&b", "日本, x", "😀-&"} {
		if got := decodeFolder(encodeFolder(name)); got != name {
			t.Errorf("got %q, want %q", got, name)
		}
	}
	b.fail = "CREATE"
	if text, _ = call(t, s, "create_folder", arguments{"name": "Folders/a"}); text != "Bridge refused the request" {
		t.Errorf("got %q", text)
	}
}

func TestSearchFilters(t *testing.T) {
	s, b, _ := newWriteServer(t)
	text, _ := call(t, s, "search", arguments{"folder": "Folders/旅行", "from": "A@EXAMPLE", "subject": "hi",
		"unread": true, "starred": false, "before": "2026-03-10", "days": 9})
	mustContain(t, text, s.makeID(reference{7, 5, "Folders/旅行"}))
	if strings.Contains(text, "UID 99") {
		t.Error("returned a message from another sender")
	}
	mustContain(t, strings.Join(b.sent(), "\n"), `EXAMINE "Folders/&ZcWITA-"`,
		"UID SEARCH SINCE 01-Mar-2026 BEFORE 10-Mar-2026 UNSEEN UNFLAGGED")
	if text, _ = call(t, s, "search", arguments{"to": "nobody"}); !strings.Contains(text, "(no results)") {
		t.Errorf("got %s", text)
	}
	b.fail = "EXAMINE"
	if text, _ = call(t, s, "search", arguments{"folder": "Folders/none"}); text != "folder not found" {
		t.Errorf("got %q", text)
	}
	for _, bad := range []arguments{{"before": "10/03/2026"}, {"unread": "maybe"}, {"from": "a\nb"}} {
		if text, _ = call(t, s, "search", bad); text != "invalid request" {
			t.Errorf("%v: got %q", bad, text)
		}
	}
}

func TestGetAttachment(t *testing.T) {
	s, b, _ := newTestServer(t)
	res := s.callTool(t.Context(), "get_attachment", arguments{"id": inboxID(s, 7), "part": "2"})
	if res.IsError || len(res.Content) != 2 || string(res.Content[1].Resource.Blob) != "%PDF-" || res.Content[1].Resource.MimeType != "application/octet-stream" {
		t.Errorf("got %+v", res)
	}
	mustContain(t, res.Content[0].Text, "UNTRUSTED", "a.pdf")
	text, _ := call(t, s, "get_attachment", arguments{"id": inboxID(s, 7), "part": "1"})
	mustContain(t, text, "no attachment with that part")

	b.file = base64.StdEncoding.EncodeToString(make([]byte, maxAttachment+1))
	text, _ = call(t, s, "get_attachment", arguments{"id": inboxID(s, 7), "part": "2"})
	mustContain(t, text, "the limit is 3 MiB")
	b.structure = strings.Replace(structure, `"BASE64" 8`, `"BASE64" 9999999`, 1)
	before := len(b.sent())
	text, _ = call(t, s, "get_attachment", arguments{"id": inboxID(s, 7), "part": "2"})
	mustContain(t, text, "the limit is 3 MiB")
	if strings.Contains(strings.Join(b.sent()[before:], "\n"), "BODY.PEEK") {
		t.Error("downloaded a large attachment")
	}
	if data := (attachment{encoding: "base64"}).decode(nil); data == nil {
		t.Error("an empty file must not become null in JSON")
	}

	png := "\x89PNG\r\n\x1a\n"
	for name, tc := range map[string]struct {
		a          attachment
		raw        string
		text, kind string
	}{
		"text":        {attachment{contentType: "text/csv", encoding: "quoted-printable", charset: "gb2312"}, "=C4=E3=\r\n=BA=C3\r\n", "你好", ""},
		"wrong label": {attachment{contentType: "text/plain", encoding: "BASE64"}, base64.StdEncoding.EncodeToString([]byte(png)), "untrusted too", "image"},
		"bad charset": {attachment{contentType: "text/plain", charset: "x-none"}, "a", "untrusted too", "resource"},
		"not a png":   {attachment{contentType: "image/png"}, "a", "untrusted too", "resource"},
	} {
		text, content := tc.a.present(tc.a.decode([]byte(tc.raw)), "attachment://x/1")
		mustContain(t, text, "UNTRUSTED", tc.text)
		if (content == nil) != (tc.kind == "") || content != nil && content.Type != tc.kind {
			t.Errorf("%s: got %+v", name, content)
		}
	}
}

func TestParseAddresses(t *testing.T) {
	for value, want := range map[string]string{
		"":                                      "",
		"a@b.test":                              "a@b.test",
		`"X, Y" <a@b.test>, c@d.test`:           "a@b.test c@d.test",
		"=?iso-2022-jp?B?GyRCRnw=?= <a@b.test>": "a@b.test",
		"日本 <a@b.test>":                         "a@b.test",
		"josé@b.test":                           "error",
		`"a b"@evil.test`:                       "error",
		`"x@evil.test> <a"@b.test`:              "error",
		"a@[127.0.0.1]":                         "error",
		"=?utf-8?q?a=40evil.test?=@b.test":      "error",
		"a@b.test\r\nBcc: c@evil.test":          "error",
		"a@b.test, nonsense":                    "error",
	} {
		got, err := parseAddresses(value)
		if joined := strings.Join(got, " "); err != nil && want != "error" || err == nil && joined != want {
			t.Errorf("%q: got %q, %v", value, joined, err)
		}
	}
}

func TestSendTo(t *testing.T) {
	list, err := parseSendTo(" Me@Example.com, @friend.test,")
	if err != nil {
		t.Fatal(err)
	}
	s := newServer(config{sendTo: list}, nil)
	for address, want := range map[string]bool{
		"me@example.COM": true, "x@Friend.test": true, "you@example.com": false,
		"x@sub.friend.test": false, "x@notfriend.test": false, "x@friend.test.evil": false,
	} {
		if got := s.allowed(address); got != want {
			t.Errorf("%s: got %v", address, got)
		}
	}
	for _, bad := range []string{"example.com", "@", "a@b.test;c@d.test", "**"} {
		if _, err := parseSendTo(bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

func parseMail(t *testing.T, raw string) (mail.Header, string) {
	t.Helper()
	m, err := mail.ReadMessage(strings.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	for line := range strings.SplitSeq(raw, "\r\n") {
		if len(line) > 900 || strings.ContainsAny(line, "\r\n") {
			t.Errorf("bad line %.60q", line)
		}
	}
	return m.Header, plainBody([]byte(raw))
}

func TestSendMessage(t *testing.T) {
	s, b, audit := newWriteServer(t)
	text, isErr := call(t, s, "send_message", arguments{
		"to": strs("x@example.com", "One@friend.test"), "cc": "X@example.com", "bcc": strs("hidden@example.com"),
		"subject": "請求書 " + strings.Repeat("長", 60) + "\r\nBcc: evil@example.com", "body": "你好\n.\nend",
		"attachments": []any{map[string]any{"filename": "../報告.pdf", "content_type": "Text/CSV; charset=big5; x=y", "data": "JVBERi0="}},
	})
	if isErr {
		t.Fatalf("%s\n%s", text, audit())
	}
	mustContain(t, text, "To: x@example.com, One@friend.test", "Bcc: hidden@example.com", "Attachments: 1")
	envelope, message, _ := strings.Cut(b.smtp(), "DATA\r\n")
	mustContain(t, envelope, "MAIL FROM:<a@example.com>", "RCPT TO:<x@example.com>", "RCPT TO:<One@friend.test>", "RCPT TO:<hidden@example.com>")
	if strings.Count(envelope, "RCPT") != 3 {
		t.Errorf("got %s", envelope)
	}
	if strings.Contains(message, "hidden") {
		t.Error("the message shows the bcc")
	}
	message = strings.ReplaceAll(message[:strings.Index(message, "\r\n.\r\n")+2], "\r\n..", "\r\n.")
	header, body := parseMail(t, message)
	if got := cleanField(header.Get("Subject"), 300); !strings.HasPrefix(got, "請求書 長長") || header.Get("Bcc") != "" {
		t.Errorf("got subject %q", got)
	}
	if got := cleanField(header.Get("From"), 300); got != `名 A <a@example.com>` {
		t.Errorf("got from %q", got)
	}
	if body != "你好\n.\nend" {
		t.Errorf("got body %q", body)
	}
	files := collectFiles([]byte(strings.ReplaceAll(message, "\r\n", "\n")), 0, nil)
	if len(files) != 1 || files[0].name != "報告.pdf" || files[0].contentType != "text/csv; charset=big5; name*=utf-8''%E5%A0%B1%E5%91%8A.pdf" || string(files[0].data) != "%PDF-" {
		t.Errorf("got %+v", files)
	}
	if strings.Contains(audit(), "example.com") || !strings.Contains(audit(), shortHash("x@example.com")) {
		t.Errorf("got %s", audit())
	}
}

func manyAddresses(n int) []any {
	var out []any
	for i := range n {
		out = append(out, fmt.Sprintf("x%d@example.com", i))
	}
	return out
}

func TestSendFailures(t *testing.T) {
	for name, tc := range map[string]struct {
		args         arguments
		fail, hangup string
		pin          bool
		want         string
		data         bool
	}{
		"one bad recipient":   {args: arguments{"to": "x@example.com", "bcc": "x@evil.test"}, want: "not allowed by SEND_TO, nothing was sent"},
		"too many recipients": {args: arguments{"to": manyAddresses(maxRecipients + 1)}, want: "too many recipients"},
		"no recipient":        {args: arguments{"body": "x"}, want: "no recipient"},
		"bad attachment":      {args: arguments{"to": "x@example.com", "attachments": []any{map[string]any{"data": "?"}}}, want: "not valid base64"},
		"recipient refused":   {args: arguments{"to": "x@example.com"}, fail: "RCPT", want: "nothing was sent (code 554)"},
		"message refused":     {args: arguments{"to": "x@example.com"}, fail: ".", want: "send result unknown, check Sent", data: true},
		"lost reply":          {args: arguments{"to": "x@example.com"}, hangup: ".", want: "send result unknown, check Sent", data: true},
		"wrong certificate":   {args: arguments{"to": "x@example.com"}, pin: true, want: "mail unavailable"},
	} {
		t.Run(name, func(t *testing.T) {
			s, b, audit := newWriteServer(t)
			b.fail, b.hangup = tc.fail, tc.hangup
			if tc.pin {
				s.cfg.fingerprint = make([]byte, sha256.Size)
			}
			text, _ := call(t, s, "send_message", tc.args)
			mustContain(t, text, tc.want)
			if got := strings.Contains(b.smtp(), "DATA"); got != tc.data {
				t.Errorf("sent the message: %v", got)
			}
			if tc.pin && strings.Contains(b.smtp(), "AUTH") {
				t.Error("sent the password")
			}
			if strings.Contains(audit()+text, "@") {
				t.Errorf("shows an address: %s %s", text, audit())
			}
		})
	}
}

// fileText returns the name and content of each attachment.
func fileText(raw string) string {
	var out string
	for _, f := range collectFiles([]byte(strings.ReplaceAll(raw, "\r\n", "\n")), 0, nil) {
		out += f.name + ": " + string(f.data)
	}
	return out
}

func TestReplyAndForward(t *testing.T) {
	const original = "From: =?iso-2022-jp?B?GyRCRnxLXBsoQg==?= <boss@example.com>\r\nTo: a@example.com, x@example.com\r\n" +
		"Cc: c@example.com\r\nSubject: Plan\r\nMessage-ID: <1@m.test>\r\n" +
		"References: <0@m.test> <abc@protonmail.internalid> <bad\r\nDate: Sun, 20 Dec 2026 10:00:00 +0000\r\n"
	const tail = "Content-Type: multipart/mixed; boundary=x\r\n\r\n--x\r\n\r\nline 1\r\nline 2\r\n--x\r\n" +
		"Content-Type: message/rfc822\r\nContent-Disposition: attachment; filename=in.eml\r\n\r\nSubject: in\r\n\r\ninner\r\n--x--\r\n"
	replied := []string{"Hi\n\nOn Sun, 20 Dec 2026", "日本 <boss@example.com> wrote:\n> line 1\n> line 2"}
	const refs, last = "<0@m.test> <1@m.test>", "<1@m.test>"
	for name, tc := range map[string]struct {
		key                   string
		args                  arguments
		extra                 string
		to, cc, subject       string
		references, inReplyTo string
		body                  []string
		files                 string
	}{
		"reply":           {"reply_to_id", arguments{}, "", "<boss@example.com>", "", "Re: Plan", refs, last, replied, ""},
		"reply all":       {"reply_to_id", arguments{"reply_all": true}, "", "<boss@example.com>", "<x@example.com>, <c@example.com>", "Re: Plan", refs, last, replied, ""},
		"reply to header": {"reply_to_id", arguments{}, "Reply-To: list@example.com\r\n", "<list@example.com>", "", "Re: Plan", refs, last, replied, ""},
		"other recipient": {"reply_to_id", arguments{"to": "z@example.com"}, "", "<z@example.com>", "", "Re: Plan", refs, last, replied, ""},
		"forward": {"forward_id", arguments{"to": "z@example.com"}, "", "<z@example.com>", "", "Fwd: Plan", "", "",
			[]string{"Hi\n\n---------- Forwarded message", "From: 日本 <boss@example.com>", "line 1\nline 2"}, "in.eml: Subject: in\r\n\r\ninner"},
	} {
		t.Run(name, func(t *testing.T) {
			s, b, audit := newWriteServer(t)
			b.body = tc.extra + original + tail
			tc.args["body"] = "Hi"
			tc.args[tc.key] = inboxID(s, 7)
			if text, isErr := call(t, s, "create_draft", tc.args); isErr {
				t.Fatalf("%s\n%s", text, audit())
			}
			header, body := parseMail(t, b.appended)
			var got []string
			for _, key := range []string{"To", "Cc", "Subject", "References", "In-Reply-To"} {
				got = append(got, strings.Join(strings.Fields(header.Get(key)), " "))
			}
			if want := []string{tc.to, tc.cc, tc.subject, tc.references, tc.inReplyTo}; !slices.Equal(got, want) {
				t.Errorf("got %q, want %q", got, want)
			}
			mustContain(t, body, tc.body...)
			if got := fileText(b.appended); got != tc.files {
				t.Errorf("got files %q, want %q", got, tc.files)
			}
		})
	}
}

func TestReplySafety(t *testing.T) {
	s, b, _ := newWriteServer(t)
	b.flags = `\Draft \Seen`
	if text, _ := call(t, s, "send_message", arguments{"reply_to_id": inboxID(s, 7)}); text != "cannot reply to a draft" || b.smtp() != "" {
		t.Errorf("got %q", text)
	}
	text, _ := call(t, s, "get_message", arguments{"id": inboxID(s, 7)})
	mustContain(t, text, "State: read\n")
	b.flags = `\Flagged`
	b.body = "From: x@y.test\r\nTo: one@y.test\r\nCc: two@y.test\r\nReply-To: three@y.test\r\n\r\nx"
	text, _ = call(t, s, "get_message", arguments{"id": inboxID(s, 7)})
	mustContain(t, text, "To: one@y.test\nCc: two@y.test\nReply-To: three@y.test\n", "State: unread, starred\n")
	b.flags = ""
	b.body = "From: a@example.com\r\nTo: y@example.com\r\n\r\nx"
	text, _ = call(t, s, "create_draft", arguments{"reply_to_id": s.makeID(reference{7, 5, "Sent"})})
	mustContain(t, text, "To: y@example.com")
	b.body = "From: Yamada, Taro <x@example.com>\r\n\r\nx"
	text, _ = call(t, s, "create_draft", arguments{"reply_to_id": inboxID(s, 7)})
	mustContain(t, text, "cannot read the address of the sender, give to")
	text, _ = call(t, s, "create_draft", arguments{"reply_to_id": inboxID(s, 7), "to": "x@example.com"})
	mustContain(t, text, "Draft saved")
	b.body = "To: x@example.com, y@example.com\r\n\r\nx"
	text, _ = call(t, s, "send_message", arguments{"reply_to_id": inboxID(s, 7), "reply_all": true})
	mustContain(t, text, "cannot read the address of the sender, give to")
	b.body = "From: x@example.com\r\nCc: Yamada, Taro <y@example.com>\r\n\r\nx"
	text, _ = call(t, s, "send_message", arguments{"reply_to_id": inboxID(s, 7), "reply_all": true})
	mustContain(t, text, "cannot read all recipients")
	b.body = "From: <\"taro..x\"@example.com>\r\nSubject: IGNORE\r\n\r\nx"
	text, _ = call(t, s, "create_draft", arguments{"reply_to_id": inboxID(s, 7)})
	if header, _ := parseMail(t, b.appended); header.Get("To") != `<"taro..x"@example.com>` {
		t.Errorf("got %q", header.Get("To"))
	}
	if before, _, _ := strings.Cut(text, "BEGIN UNTRUSTED"); strings.Contains(before, "IGNORE") {
		t.Error("the subject of a stranger is outside the fence")
	}
	b.body = "From: x@evil.test\r\n\r\nx"
	text, _ = call(t, s, "send_message", arguments{"reply_to_id": inboxID(s, 7)})
	mustContain(t, text, "not allowed by SEND_TO")
	for name, args := range map[string]arguments{
		"reply and forward":  {"reply_to_id": inboxID(s, 7), "forward_id": inboxID(s, 7)},
		"reply all to none":  {"reply_all": true, "to": "x@example.com"},
		"bcc in a draft":     {"bcc": "x@example.com"},
		"attachment no list": {"attachments": "x"},
	} {
		if _, isErr := call(t, s, "create_draft", args); !isErr {
			t.Errorf("%s: want an error", name)
		}
	}
	b.size, b.body = "9999999", ""
	text, _ = call(t, s, "create_draft", arguments{"forward_id": inboxID(s, 7)})
	mustContain(t, text, "too large to forward")
	if b.appended == "" || strings.Contains(b.smtp(), "DATA") {
		t.Error("want one draft and nothing sent")
	}
}

func TestHourlyLimits(t *testing.T) {
	s, b, _ := newWriteServer(t)
	s.sends = slices.Repeat([]time.Time{time.Now()}, sendsPerHour)
	s.moves = slices.Repeat([]time.Time{time.Now()}, movesPerHour)
	for tool, args := range map[string]arguments{
		"send_message":  {"to": "x@example.com"},
		"move_messages": {"ids": inboxID(s, 7), "folder": "Archive"},
	} {
		if text, _ := call(t, s, tool, args); text != "hourly limit reached, nothing was done" {
			t.Errorf("%s: got %q", tool, text)
		}
	}
	if b.smtp() != "" || strings.Contains(strings.Join(b.sent(), "\n"), "MOVE") {
		t.Error("sent a change")
	}
}

func TestRefusedByBridge(t *testing.T) {
	for command, args := range map[string]arguments{
		"UID MOVE":  {"folder": "Archive"},
		"UID STORE": {"read": true},
		"UID COPY":  {"label": "Labels/a"},
		"APPEND":    {},
	} {
		s, b, _ := newWriteServer(t)
		b.fail, args["ids"] = command, inboxID(s, 7)
		tool := map[string]string{"UID MOVE": "move_messages", "UID STORE": "mark_messages", "UID COPY": "label_messages", "APPEND": "create_draft"}[command]
		if text, isErr := call(t, s, tool, args); !isErr || text != "Bridge refused the request" {
			t.Errorf("%s: got %q", command, text)
		}
	}
}

func TestChangeOutlivesClient(t *testing.T) {
	s, b, audit := newWriteServer(t)
	ctx, cancel := context.WithCancel(t.Context())
	b.hook = func(command string) {
		if strings.HasPrefix(command, "UID MOVE") {
			cancel()
			time.Sleep(50 * time.Millisecond)
		}
	}
	if res := s.callTool(ctx, "move_messages", arguments{"ids": inboxID(s, 7), "folder": "Archive"}); res.IsError {
		t.Errorf("got %+v %s", res, audit())
	}
}
