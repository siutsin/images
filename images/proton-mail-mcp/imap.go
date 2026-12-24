package main

import (
	"bufio"
	"cmp"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf16"
)

const (
	maxLine    = 1 << 20
	maxLiteral = 5 << 20
	maxFetch   = 512 << 10
	maxScan    = 2000

	inbox  = "INBOX"
	drafts = "Drafts"

	headerPeek   = "[HEADER.FIELDS (FROM TO SUBJECT DATE)]<0.16384>"
	internalPeek = "[HEADER.FIELDS (X-PM-INTERNAL-ID)]"
	wholeMessage = "[]<0.524288>" // maxFetch bytes.
)

var (
	literalRE = regexp.MustCompile(`\{(\d+)\}$`)
	quotedRE  = regexp.MustCompile(`"(?:\\.|[^"\\])*"`)
	fetchRE   = regexp.MustCompile(`^\* \d+ FETCH \(`)
	uidRE     = regexp.MustCompile(`\bUID (\d+)`)
	sizeRE    = regexp.MustCompile(`\bRFC822\.SIZE (\d+)`)
	flagsRE   = regexp.MustCompile(`\bFLAGS \(([^)]*)\)`)
	validRE   = regexp.MustCompile(`\[UIDVALIDITY (\d+)\]`)
	totalRE   = regexp.MustCompile(`\bMESSAGES (\d+)`)
	folderRE  = regexp.MustCompile(`&[A-Za-z0-9+,]*-`)
	unseenRE  = regexp.MustCompile(`\bUNSEEN (\d+)`)
)

type config struct {
	addr, smtpAddr string
	user, password string
	fingerprint    []byte
	fromName       string
	write          bool
	sendTo         []string
}

// tls pins the certificate that Bridge uses for IMAP and SMTP.
func (c config) tls() *tls.Config {
	return &tls.Config{
		// Bridge uses a self-signed certificate. VerifyConnection pins it.
		InsecureSkipVerify: true, //nolint:gosec // The fingerprint pin replaces chain checks.
		VerifyConnection: func(state tls.ConnectionState) error {
			sum := sha256.Sum256(state.PeerCertificates[0].Raw)
			if subtle.ConstantTimeCompare(sum[:], c.fingerprint) != 1 {
				return errors.New("tls fingerprint mismatch")
			}
			return nil
		},
	}
}

// refusedError is a NO or BAD answer to the named command.
type refusedError string

func (e refusedError) Error() string { return "imap " + string(e) + " failed" }

// deadlineConn renews an idle deadline on each read and write, up to a total
// limit. Bridge sends keepalive lines during long searches.
type deadlineConn struct {
	net.Conn
	idle time.Duration
	end  time.Time
}

func (c deadlineConn) renew() error {
	next := time.Now().Add(c.idle)
	if next.After(c.end) {
		next = c.end
	}
	return c.SetDeadline(next)
}

func (c deadlineConn) Read(b []byte) (int, error) {
	if err := c.renew(); err != nil {
		return 0, err
	}
	return c.Conn.Read(b)
}

func (c deadlineConn) Write(b []byte) (int, error) {
	if err := c.renew(); err != nil {
		return 0, err
	}
	return c.Conn.Write(b)
}

type session struct {
	conn net.Conn
	r    *bufio.Reader
	tag  int
}

// response is one server response: its text without literals, and the literals.
type response struct {
	text     string
	literals [][]byte
}

type fetched struct {
	uid, size uint64
	flags     []string
	response
}

// internalID is the Proton id of a message fetched with internalPeek.
func (f fetched) internalID() string { return readHeader(f.literals[0])["x-pm-internal-id"] }

func (f fetched) has(flag string) bool { return slices.Contains(f.flags, flag) }

// connect logs in. It sends the password only after the certificate matches the
// pinned fingerprint.
func connect(ctx context.Context, cfg config, idle, total time.Duration) (*session, error) {
	if cfg.user == "" || cfg.password == "" || len(cfg.fingerprint) != sha256.Size {
		return nil, errors.New("not configured")
	}
	dialer := net.Dialer{Timeout: idle}
	raw, err := dialer.DialContext(ctx, "tcp", cfg.addr)
	if err != nil {
		return nil, err
	}
	context.AfterFunc(ctx, func() {
		_ = raw.Close() //nolint:errcheck // This only unblocks a call that the client left.
	})
	conn := deadlineConn{raw, idle, time.Now().Add(total)}
	s := &session{conn: conn, r: bufio.NewReaderSize(conn, maxLine)}
	if err := s.login(ctx, cfg); err != nil {
		return nil, errors.Join(err, raw.Close())
	}
	return s, nil
}

func (s *session) login(ctx context.Context, cfg config) error {
	greeting, err := s.read()
	if err != nil {
		return err
	}
	if !strings.HasPrefix(greeting.text, "* OK") {
		return errors.New("unexpected greeting")
	}
	if _, err = s.command("STARTTLS"); err != nil {
		return err
	}
	if s.r.Buffered() > 0 {
		return errors.New("plaintext data after STARTTLS")
	}
	conn := tls.Client(s.conn, cfg.tls())
	if err = conn.HandshakeContext(ctx); err != nil {
		return err
	}
	s.conn = conn
	s.r.Reset(conn)
	_, err = s.command("LOGIN " + quote(cfg.user) + " " + quote(cfg.password))
	return err
}

// open selects a folder and returns its UIDVALIDITY. Without write, Bridge
// refuses every change.
func (s *session) open(folder string, write bool) (uint64, error) {
	name := "EXAMINE"
	if write {
		name = "SELECT"
	}
	resps, err := s.command(name + " " + quote(encodeFolder(folder)))
	if _, refused := errors.AsType[refusedError](err); refused {
		return 0, userError("folder not found")
	}
	for _, resp := range resps {
		if validity := number(validRE, resp.text); validity != 0 {
			return validity, err
		}
	}
	return 0, cmp.Or(err, errors.New("folder without UIDVALIDITY"))
}

func (s *session) close() {
	_, _ = s.command("LOGOUT") //nolint:errcheck // The result is already read, and nothing was written.
	_ = s.conn.Close()         //nolint:errcheck // Bridge can close first after LOGOUT.
}

func quote(v string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(v) + `"`
}

// command sends one command and returns the untagged responses before its
// result. Errors name the command only, because arguments can hold secrets.
func (s *session) command(line string) ([]response, error) {
	name, _, _ := strings.Cut(line, " ")
	tag, err := s.send(name, line)
	if err != nil {
		return nil, err
	}
	return s.finish(name, tag)
}

func (s *session) send(name, line string) (string, error) {
	if strings.ContainsAny(line, "\r\n\x00") {
		return "", fmt.Errorf("imap %s: control character in argument", name)
	}
	s.tag++
	tag := "a" + strconv.Itoa(s.tag) + " "
	_, err := io.WriteString(s.conn, tag+line+"\r\n")
	return tag, err
}

func (s *session) finish(name, tag string) ([]response, error) {
	var out []response
	for {
		resp, err := s.read()
		if err != nil {
			return nil, err
		}
		if status, ok := strings.CutPrefix(resp.text, tag); ok {
			if !strings.HasPrefix(status, "OK") {
				return nil, refusedError(name)
			}
			return out, nil
		}
		out = append(out, resp)
	}
}

// appendDraft stores a message in Drafts.
func (s *session) appendDraft(message []byte) error {
	// Without a date, a search that has a date range can miss the draft.
	date := time.Now().Format("02-Jan-2006 15:04:05 -0700")
	tag, err := s.send("APPEND", fmt.Sprintf(`APPEND "%s" (\Seen) "%s" {%d}`, drafts, date, len(message)))
	if err != nil {
		return err
	}
	var resp response
	for !strings.HasPrefix(resp.text, "+") {
		if resp, err = s.read(); err != nil {
			return err
		}
		if strings.HasPrefix(resp.text, tag) {
			return refusedError("APPEND")
		}
	}
	if _, err = s.conn.Write(append(message, "\r\n"...)); err != nil {
		return err
	}
	_, err = s.finish("APPEND", tag)
	return err
}

func (s *session) read() (response, error) {
	var resp response
	for {
		line, err := s.r.ReadSlice('\n')
		if err != nil {
			return resp, err
		}
		if len(resp.text)+len(line) > maxLine {
			return resp, errors.New("imap response too large")
		}
		resp.text += strings.TrimRight(string(line), "\r\n")
		m := literalRE.FindStringSubmatchIndex(resp.text)
		if m == nil {
			return resp, nil
		}
		size, err := strconv.Atoi(resp.text[m[2]:m[3]])
		if err != nil || size > maxLiteral {
			return resp, userError("message or attachment too large")
		}
		resp.text = resp.text[:m[0]]
		literal := make([]byte, size)
		if _, err := io.ReadFull(s.r, literal); err != nil {
			return resp, err
		}
		resp.literals = append(resp.literals, literal)
	}
}

// filter holds the search terms. Bridge handles the dates, the flags and an
// ASCII query. It matches raw headers, so the other terms are matched here.
type filter struct {
	since, before     time.Time
	flags             string
	query             string
	from, to, subject string
	limit             int
}

func (f filter) decodedQuery() bool {
	return strings.ContainsFunc(f.query, func(r rune) bool { return r > unicode.MaxASCII })
}

func (f filter) matches(raw []byte) bool {
	header := readHeader(raw)
	for name, want := range map[string]string{"from": f.from, "to": f.to, "subject": f.subject} {
		if !strings.Contains(squash(cleanField(header[name], maxHeader)), squash(want)) {
			return false
		}
	}
	return !f.decodedQuery() || strings.Contains(
		squash(cleanField(header["from"], 300)+"\n"+cleanField(header["subject"], 300)+"\n"+plainBody(raw)), squash(f.query))
}

// search returns the newest matching UIDs, newest first.
func (s *session) search(f filter, limit int) ([]uint64, error) {
	const day = "02-Jan-2006"
	line := "UID SEARCH SINCE " + f.since.Format(day)
	if !f.before.IsZero() {
		line += " BEFORE " + f.before.Format(day)
	}
	line += f.flags
	if f.query != "" && !f.decodedQuery() {
		line += " TEXT " + quote(f.query)
	}
	uids, err := s.searchUIDs(line)
	return uids[:min(limit, len(uids))], err
}

func (s *session) searchUIDs(command string) ([]uint64, error) {
	resps, err := s.command(command)
	if err != nil {
		return nil, err
	}
	var uids []uint64
	for _, resp := range resps {
		list, ok := strings.CutPrefix(resp.text, "* SEARCH")
		if !ok {
			continue
		}
		for field := range strings.FieldsSeq(list) {
			uid, err := strconv.ParseUint(field, 10, 32)
			if err != nil {
				return nil, errors.New("bad search response")
			}
			uids = append(uids, uid)
		}
	}
	slices.Sort(uids)
	slices.Reverse(uids)
	return uids, nil
}

// fetch returns the responses that hold item for the requested UIDs. Bridge
// can add unsolicited FETCH responses, and it sends the UID after the data.
func (s *session) fetch(uids []uint64, items, item string) ([]fetched, error) {
	if len(uids) == 0 {
		return nil, nil
	}
	resps, err := s.command("UID FETCH " + uidSet(uids) + " (" + items + ")")
	if err != nil {
		return nil, err
	}
	var out []fetched
	for _, resp := range resps {
		// Quoted strings are mail content, so they must not match UID.
		attrs := quotedRE.ReplaceAllString(resp.text, `""`)
		if !fetchRE.MatchString(attrs) || !strings.Contains(attrs, item) {
			continue
		}
		uid := number(uidRE, attrs)
		if slices.Contains(uids, uid) {
			var flags []string
			if m := flagsRE.FindStringSubmatch(attrs); m != nil {
				flags = strings.Fields(m[1])
			}
			out = append(out, fetched{uid, number(sizeRE, attrs), flags, resp})
		}
	}
	return out, nil
}

// fetchBody is fetch for items that arrive as one literal.
func (s *session) fetchBody(uids []uint64, section string) ([]fetched, error) {
	rows, err := s.fetch(uids, "RFC822.SIZE FLAGS BODY.PEEK"+section, "BODY[")
	return slices.DeleteFunc(rows, func(f fetched) bool { return len(f.literals) != 1 }), err
}

// find returns the newest matches with at least their summary headers. The
// bool reports that it did not check older messages.
func (s *session) find(f filter) ([]fetched, bool, error) {
	section, size, most := headerPeek, 100, maxScan+1
	if f.decodedQuery() {
		section, size = wholeMessage, 10
	} else if f.from+f.to+f.subject == "" {
		most = f.limit
	}
	uids, err := s.search(f, most)
	if err != nil {
		return nil, false, err
	}
	var found []fetched
	for batch := range slices.Chunk(uids[:min(maxScan, len(uids))], size) {
		rows, err := s.fetchBody(batch, section)
		if err != nil {
			return nil, false, err
		}
		slices.SortFunc(rows, newestFirst)
		for _, row := range rows {
			if !f.matches(row.literals[0]) {
				continue
			}
			if found = append(found, row); len(found) == f.limit {
				return found, false, nil
			}
		}
	}
	return found, len(uids) > maxScan, nil
}

func newestFirst(a, b fetched) int { return cmp.Compare(b.uid, a.uid) }

// squash drops case and white space. Chinese and Japanese mail can break a
// line in the middle of a word.
func squash(text string) string {
	return strings.ToLower(strings.Join(strings.Fields(text), ""))
}

func number(re *regexp.Regexp, text string) uint64 {
	m := re.FindStringSubmatch(text)
	if m == nil {
		return 0
	}
	n, err := strconv.ParseUint(m[1], 10, 64)
	if err != nil {
		return 0
	}
	return n
}

// uidSet joins UIDs for a command.
func uidSet(uids []uint64) string {
	set := make([]string, len(uids))
	for i, uid := range uids {
		set[i] = strconv.FormatUint(uid, 10)
	}
	return strings.Join(set, ",")
}

type folderInfo struct {
	name          string
	total, unread uint64
}

func (s *session) folders() ([]folderInfo, error) {
	resps, err := s.command(`LIST "" "*"`)
	if err != nil {
		return nil, err
	}
	var out []folderInfo
	for _, resp := range resps {
		names := quotedRE.FindAllString(resp.text, -1)
		if !strings.HasPrefix(resp.text, "* LIST ") || len(names) == 0 || strings.Contains(resp.text, `\Noselect`) {
			continue
		}
		// Bridge writes names with strconv.Quote.
		raw, err := strconv.Unquote(names[len(names)-1])
		if err != nil {
			return nil, errors.New("bad folder name")
		}
		status, err := s.command("STATUS " + quote(raw) + " (MESSAGES UNSEEN)")
		if err != nil {
			return nil, err
		}
		info := folderInfo{name: decodeFolder(raw)}
		for _, line := range status {
			attrs := quotedRE.ReplaceAllString(line.text, "")
			info.total = max(info.total, number(totalRE, attrs))
			info.unread = max(info.unread, number(unseenRE, attrs))
		}
		out = append(out, info)
	}
	return out, nil
}

// trashHolds reports if Trash has one of the messages. It leaves Trash open.
func (s *session) trashHolds(rows []fetched) (bool, error) {
	if _, err := s.open(trash, false); err != nil {
		return false, err
	}
	for _, row := range rows {
		same, err := s.searchUIDs(fmt.Sprintf("UID SEARCH LARGER %d SMALLER %d", max(row.size, 1)-1, row.size+1))
		if err != nil {
			return false, err
		}
		found, err := s.fetchBody(same, internalPeek)
		if err != nil || slices.ContainsFunc(found, func(f fetched) bool { return f.internalID() == row.internalID() }) {
			return true, err
		}
	}
	return false, nil
}

// folderBase64 is the alphabet of IMAP folder names (RFC 3501, 5.1.3).
var folderBase64 = base64.NewEncoding("ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+,").WithPadding(base64.NoPadding)

func encodeFolder(name string) string {
	var out strings.Builder
	var wide []byte
	flush := func() {
		if len(wide) > 0 {
			out.WriteString("&" + folderBase64.EncodeToString(wide) + "-")
			wide = nil
		}
	}
	for _, r := range name {
		if r < ' ' || r > '~' {
			for _, unit := range utf16.Encode([]rune{r}) {
				wide = binary.BigEndian.AppendUint16(wide, unit)
			}
			continue
		}
		flush()
		out.WriteRune(r)
		if r == '&' {
			out.WriteByte('-')
		}
	}
	flush()
	return out.String()
}

// decodeFolder keeps parts that are not valid.
func decodeFolder(name string) string {
	return folderRE.ReplaceAllStringFunc(name, func(word string) string {
		if word == "&-" {
			return "&"
		}
		wide, err := folderBase64.DecodeString(word[1 : len(word)-1])
		if err != nil || len(wide)%2 != 0 {
			return word
		}
		units := make([]uint16, len(wide)/2)
		for i := range units {
			units[i] = binary.BigEndian.Uint16(wide[2*i:])
		}
		return string(utf16.Decode(units))
	})
}
