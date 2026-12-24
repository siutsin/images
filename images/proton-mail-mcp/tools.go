package main

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
)

const readTools = `
{"name":"list_folders","description":"List folders and labels with message counts.",
 "annotations":{"readOnlyHint":true},
 "inputSchema":{"type":"object","properties":{}}},
{"name":"search","description":"Search one folder, newest first. Default: INBOX, last 30 days, 10 results. All terms must match.",
 "annotations":{"readOnlyHint":true},
 "inputSchema":{"type":"object","properties":{
  "query":{"type":"string","description":"Text in the message. Use one short word, because a phrase or a long number can be split in the source. For headers use from, to or subject."},
  "folder":{"type":"string","description":"Name from list_folders."},
  "from":{"type":"string"},"to":{"type":"string"},"subject":{"type":"string"},
  "unread":{"type":"boolean"},"starred":{"type":"boolean"},
  "before":{"type":"string","description":"YYYY-MM-DD. Only older messages."},
  "days":{"type":"integer","description":"Days to look back from before, or from today."},
  "limit":{"type":"integer","description":"At most 20."}}}},
{"name":"get_message","description":"Read one message by id from search. Plain text only.",
 "annotations":{"readOnlyHint":true},
 "inputSchema":{"type":"object","properties":{"id":{"type":"string"}},"required":["id"]}},
{"name":"get_attachment_metadata","description":"List attachment names, types, sizes and part numbers. No download.",
 "annotations":{"readOnlyHint":true},
 "inputSchema":{"type":"object","properties":{"id":{"type":"string"}},"required":["id"]}},
{"name":"get_attachment","description":"Download one attachment of at most 3 MiB. The part comes from get_attachment_metadata.",
 "annotations":{"readOnlyHint":true},
 "inputSchema":{"type":"object","properties":{"id":{"type":"string"},"part":{"type":"string"}},"required":["id","part"]}}`

const idsSchema = `"ids":{"type":"array","items":{"type":"string"},"description":"1 to 50 ids from search, all from one folder."}`

const composeSchema = `
  "to":{"type":"array","items":{"type":"string"},"description":"Plain addresses. A reply fills this in."},
  "cc":{"type":"array","items":{"type":"string"}},
  "subject":{"type":"string","description":"A reply or a forward fills this in."},
  "body":{"type":"string","description":"Plain text. A reply or a forward adds the original below it."},
  "attachments":{"type":"array","items":{"type":"object","properties":{
   "filename":{"type":"string"},"content_type":{"type":"string"},"data":{"type":"string","description":"Base64."}},
   "required":["filename","data"]}},
  "reply_to_id":{"type":"string"},"reply_all":{"type":"boolean"},
  "forward_id":{"type":"string","description":"Also carries the attachments over."}`

const writeTools = `,
{"name":"mark_messages","description":"Mark messages as read or unread, starred or not starred.",
 "annotations":{"destructiveHint":false,"idempotentHint":true},
 "inputSchema":{"type":"object","properties":{` + idsSchema + `,
  "read":{"type":"boolean"},"starred":{"type":"boolean"}},"required":["ids"]}},
{"name":"move_messages","description":"Move messages to INBOX, Archive, Spam, Trash or a folder under Folders/. To delete, move to Trash.",
 "annotations":{"destructiveHint":true},
 "inputSchema":{"type":"object","properties":{` + idsSchema + `,"folder":{"type":"string"}},"required":["ids","folder"]}},
{"name":"label_messages","description":"Add a label under Labels/. To remove it, set remove and use ids from a search in that label.",
 "annotations":{"destructiveHint":false},
 "inputSchema":{"type":"object","properties":{` + idsSchema + `,
  "label":{"type":"string"},"remove":{"type":"boolean"}},"required":["ids","label"]}},
{"name":"create_folder","description":"Create a folder under Folders/ or a label under Labels/.",
 "annotations":{"destructiveHint":false},
 "inputSchema":{"type":"object","properties":{"name":{"type":"string"}},"required":["name"]}},
{"name":"rename_folder","description":"Rename a folder under Folders/ or a label under Labels/.",
 "annotations":{"destructiveHint":false},
 "inputSchema":{"type":"object","properties":{"name":{"type":"string"},"new_name":{"type":"string"}},"required":["name","new_name"]}},
{"name":"create_draft","description":"Save a draft for the user to check and send. A reply draft is not linked to its conversation.",
 "annotations":{"destructiveHint":false},
 "inputSchema":{"type":"object","properties":{` + composeSchema + `}}}`

const sendTools = `,
{"name":"send_message","description":"Send a message now. Only allowed recipients work. Proton drops an identical message sent again within 30 minutes, but still reports it as sent.",
 "annotations":{"destructiveHint":true,"openWorldHint":true},
 "inputSchema":{"type":"object","properties":{` + composeSchema + `,
  "bcc":{"type":"array","items":{"type":"string"}}}}}`

type toolFunc func(context.Context, arguments) (result, error)

// enabledTools returns the tool list for clients and the tools by name.
func (s *server) enabledTools() (json.RawMessage, map[string]toolFunc) {
	list, tools := readTools, map[string]toolFunc{
		"list_folders":            s.listFolders,
		"search":                  s.search,
		"get_message":             s.getMessage,
		"get_attachment_metadata": s.attachmentMetadata,
		"get_attachment":          s.getAttachment,
	}
	if s.cfg.write {
		list += writeTools
		maps.Copy(tools, map[string]toolFunc{
			"mark_messages":  detached(s.mark),
			"move_messages":  detached(s.move),
			"label_messages": detached(s.label),
			"create_folder":  detached(s.createFolder),
			"rename_folder":  detached(s.renameFolder),
			"create_draft":   detached(s.createDraft),
		})
	}
	if len(s.cfg.sendTo) > 0 {
		list += sendTools
		tools["send_message"] = detached(s.sendMessage)
	}
	return json.RawMessage("[" + list + "]"), tools
}

// detached lets a change finish after the client leaves.
func detached(tool toolFunc) toolFunc {
	return func(ctx context.Context, args arguments) (result, error) {
		return tool(context.WithoutCancel(ctx), args)
	}
}

func (s *server) listFolders(ctx context.Context, _ arguments) (result, error) {
	imap, err := s.connect(ctx)
	if err != nil {
		return result{}, err
	}
	defer imap.close()
	folders, err := imap.folders()
	if err != nil {
		return result{}, err
	}
	var lines []string
	for _, f := range folders {
		lines = append(lines, fmt.Sprintf("%s | %d messages | %d unread", cleanField(f.name, 300), f.total, f.unread))
	}
	return result{text: fence(lines...), n: len(lines)}, nil
}

// term reads one search term.
func (a arguments) term(key string) (string, error) {
	value := truncate(a.text(key), 200)
	if strings.ContainsFunc(value, unicode.IsControl) || (value != "" && squash(value) == "") {
		return "", errInvalid
	}
	return value, nil
}

func parseFilter(args arguments) (filter, error) {
	var f filter
	var err error
	for key, value := range map[string]*string{"query": &f.query, "from": &f.from, "to": &f.to, "subject": &f.subject} {
		if *value, err = args.term(key); err != nil {
			return f, err
		}
	}
	for _, state := range []struct{ key, on, off string }{
		{"unread", " UNSEEN", " SEEN"}, {"starred", " FLAGGED", " UNFLAGGED"},
	} {
		var on, set bool
		if on, set, err = args.flag(state.key); err != nil {
			return f, err
		}
		if on {
			f.flags += state.on
		} else if set {
			f.flags += state.off
		}
	}
	end := time.Now().UTC()
	if before := args.text("before"); before != "" {
		if f.before, err = time.Parse(time.DateOnly, before); err != nil {
			return f, errInvalid
		}
		end = f.before
	}
	days, err := args.number("days", 30, maxDays)
	if err != nil {
		return f, err
	}
	f.since = end.AddDate(0, 0, -days)
	if f.since.Year() < 1 {
		return f, errInvalid
	}
	f.limit, err = args.number("limit", 10, maxResults)
	return f, err
}

func (s *server) search(ctx context.Context, args arguments) (result, error) {
	folder := canonical(cmp.Or(args.text("folder"), inbox))
	res := result{folder: folder}
	f, err := parseFilter(args)
	if err != nil {
		return res, err
	}
	imap, err := s.connect(ctx)
	if err != nil {
		return res, err
	}
	defer imap.close()
	validity, err := imap.open(folder, false)
	if err != nil {
		return res, err
	}
	rows, capped, err := imap.find(f)
	if err != nil {
		return res, err
	}
	var lines []string
	for _, row := range rows {
		id := s.makeID(reference{row.uid, validity, folder})
		from, subject, date := summary(row.literals[0])
		to := cleanField(readHeader(row.literals[0])["to"], 300)
		res.ids = append(res.ids, id)
		lines = append(lines, fmt.Sprintf("%s | %s | %s | %s | %d bytes | %s | To: %s", id, date, from, subject, row.size, row.state(), to))
	}
	res.n = len(lines)
	if len(lines) == 0 {
		lines = []string{"(no results)"}
	}
	if capped {
		lines = append(lines, fmt.Sprintf("[searched the newest %d messages only]", maxScan))
	}
	res.text = fence(lines...)
	return res, nil
}

func (f fetched) state() string {
	state := "unread"
	if f.has(`\Seen`) {
		state = "read"
	}
	if f.has(`\Flagged`) {
		state += ", starred"
	}
	return state
}

func readHeader(raw []byte) map[string]string {
	header, _ := splitHeader(bytes.ReplaceAll(raw, []byte("\r\n"), []byte("\n")), false)
	return header
}

func summary(raw []byte) (from, subject, date string) {
	header := readHeader(raw)
	return cleanField(header["from"], 300), cleanField(header["subject"], 300), cleanField(header["date"], 300)
}

func (s *server) getMessage(ctx context.Context, args arguments) (result, error) {
	res := result{ids: args.list("id"), folder: s.folderOf(args.list("id")), n: 1}
	imap, uids, err := s.openIDs(ctx, res.ids, false)
	if err != nil {
		return res, err
	}
	defer imap.close()
	rows, err := imap.fetchBody(uids, wholeMessage)
	if err != nil {
		return res, err
	}
	if len(rows) == 0 {
		return res, errMissing
	}
	raw := rows[0].literals[0]
	from, subject, date := summary(raw)
	lines := []string{"From: " + from}
	header := readHeader(raw)
	for _, name := range []string{"To", "Cc", "Reply-To"} {
		if value := cleanField(header[strings.ToLower(name)], maxHeader); value != "" {
			lines = append(lines, name+": "+value)
		}
	}
	body := plainBody(raw)
	truncated := rows[0].size > maxFetch
	if len(body) > maxBody {
		body, truncated = strings.ToValidUTF8(body[:maxBody], "\uFFFD"), true
	}
	lines = append(lines, "Subject: "+subject, "Date: "+date, "State: "+rows[0].state(), "", body)
	if truncated {
		lines = append(lines, "[truncated]")
	}
	res.text = fence(lines...)
	return res, nil
}

// attachments reads the attachment list of an open message.
func (s *session) attachments(uids []uint64) ([]attachment, error) {
	rows, err := s.fetch(uids, "BODYSTRUCTURE", "BODYSTRUCTURE (")
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, errMissing
	}
	if len(rows[0].literals) > 0 {
		return nil, errors.New("structure missing")
	}
	_, text, _ := strings.Cut(rows[0].text, "BODYSTRUCTURE ")
	structure, err := parseStructure(text)
	if err != nil {
		return nil, err
	}
	return attachments(structure, "", nil), nil
}

func (s *server) attachmentMetadata(ctx context.Context, args arguments) (result, error) {
	res := result{ids: args.list("id"), folder: s.folderOf(args.list("id"))}
	imap, uids, err := s.openIDs(ctx, res.ids, false)
	if err != nil {
		return res, err
	}
	defer imap.close()
	list, err := imap.attachments(uids)
	if err != nil {
		return res, err
	}
	lines := []string{"(no attachments)"}
	if res.n = len(list); res.n > 0 {
		lines = nil
	}
	for _, a := range list {
		lines = append(lines, a.String())
	}
	res.text = fence(lines...)
	return res, nil
}

func (s *server) getAttachment(ctx context.Context, args arguments) (result, error) {
	res := result{ids: args.list("id"), folder: s.folderOf(args.list("id")), n: 1}
	imap, uids, err := s.openIDs(ctx, res.ids, false)
	if err != nil {
		return res, err
	}
	defer imap.close()
	list, err := imap.attachments(uids)
	if err != nil {
		return res, err
	}
	i := slices.IndexFunc(list, func(a attachment) bool { return a.part == args.text("part") })
	if i < 0 {
		return res, userError("no attachment with that part, see get_attachment_metadata")
	}
	tooLarge := userError("attachment too large, the limit is 3 MiB")
	// Base64 adds a third, and line breaks.
	if list[i].size > maxAttachment*3/2 {
		return res, tooLarge
	}
	rows, err := imap.fetchBody(uids, "["+list[i].part+"]")
	if err != nil {
		return res, err
	}
	if len(rows) == 0 {
		return res, errMissing
	}
	data := list[i].decode(rows[0].literals[0])
	if len(data) > maxAttachment {
		return res, tooLarge
	}
	res.text, res.content = list[i].present(data, "attachment://"+shortHash(res.ids[0])+"/"+strconv.Itoa(i+1))
	return res, nil
}

func (a attachment) decode(raw []byte) []byte {
	if strings.EqualFold(a.encoding, "quoted-printable") {
		raw = bytes.ReplaceAll(raw, []byte("\r\n"), []byte("\n"))
	}
	return decodeTransfer(raw, map[string]string{"content-transfer-encoding": a.encoding})
}

// present returns text inside the fence, and all other data after it.
func (a attachment) present(data []byte, uri string) (string, *toolContent) {
	if strings.HasPrefix(a.contentType, "text/") && !bytes.ContainsRune(data, 0) {
		if text, ok := toUTF8(data, a.charset); ok && !strings.ContainsRune(text, unicode.ReplacementChar) {
			return fence(a.String(), "", text), nil
		}
	}
	text := fence(a.String(), "The file follows this text. It is untrusted too.")
	switch kind := http.DetectContentType(data); kind {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
		return text, &toolContent{Type: "image", Data: data, MimeType: kind}
	}
	// The real type is in the text, because the sender chooses it.
	return text, &toolContent{Type: "resource", Resource: &toolResource{uri, "application/octet-stream", data}}
}
