package main

import (
	"bufio"
	"cmp"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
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
)

const (
	maxLine  = 1 << 20
	maxFetch = 512 << 10
	maxScan  = 2000

	headerPeek   = "[HEADER.FIELDS (FROM SUBJECT DATE)]<0.16384>"
	wholeMessage = "[]<0.524288>" // maxFetch bytes.
)

var (
	literalRE = regexp.MustCompile(`\{(\d+)\}$`)
	quotedRE  = regexp.MustCompile(`"(?:\\.|[^"\\])*"`)
	fetchRE   = regexp.MustCompile(`^\* \d+ FETCH \(`)
	uidRE     = regexp.MustCompile(`\bUID (\d+)`)
	sizeRE    = regexp.MustCompile(`\bRFC822\.SIZE (\d+)`)
)

type config struct {
	addr, user, password string
	fingerprint          []byte
}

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
	response
}

// connect opens INBOX read-only. It sends the password only after the
// certificate matches the pinned fingerprint.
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
	if err := s.open(ctx, cfg); err != nil {
		return nil, errors.Join(err, raw.Close())
	}
	return s, nil
}

func (s *session) open(ctx context.Context, cfg config) error {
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
	conn := tls.Client(s.conn, &tls.Config{
		// Bridge uses a self-signed certificate. VerifyConnection pins it.
		InsecureSkipVerify: true, //nolint:gosec // The fingerprint pin replaces chain checks.
		VerifyConnection: func(state tls.ConnectionState) error {
			sum := sha256.Sum256(state.PeerCertificates[0].Raw)
			if subtle.ConstantTimeCompare(sum[:], cfg.fingerprint) != 1 {
				return errors.New("tls fingerprint mismatch")
			}
			return nil
		},
	})
	if err = conn.HandshakeContext(ctx); err != nil {
		return err
	}
	s.conn = conn
	s.r.Reset(conn)
	if _, err = s.command("LOGIN " + quote(cfg.user) + " " + quote(cfg.password)); err != nil {
		return err
	}
	_, err = s.command("EXAMINE INBOX")
	return err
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
	if strings.ContainsAny(line, "\r\n\x00") {
		return nil, fmt.Errorf("imap %s: control character in argument", name)
	}
	s.tag++
	tag := "a" + strconv.Itoa(s.tag) + " "
	if _, err := io.WriteString(s.conn, tag+line+"\r\n"); err != nil {
		return nil, err
	}
	var out []response
	for {
		resp, err := s.read()
		if err != nil {
			return nil, err
		}
		if status, ok := strings.CutPrefix(resp.text, tag); ok {
			if !strings.HasPrefix(status, "OK") {
				return nil, fmt.Errorf("imap %s failed", name)
			}
			return out, nil
		}
		out = append(out, resp)
	}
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
		if err != nil || size > maxFetch {
			return resp, errors.New("imap literal too large")
		}
		resp.text = resp.text[:m[0]]
		literal := make([]byte, size)
		if _, err := io.ReadFull(s.r, literal); err != nil {
			return resp, err
		}
		resp.literals = append(resp.literals, literal)
	}
}

// search returns the newest matching UIDs, newest first.
func (s *session) search(since time.Time, query string, limit int) ([]uint64, error) {
	line := "UID SEARCH SINCE " + since.Format("02-Jan-2006")
	if query != "" {
		line += " TEXT " + quote(query)
	}
	resps, err := s.command(line)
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
	return uids[:min(limit, len(uids))], nil
}

// fetch returns the responses that hold item for the requested UIDs. Bridge
// can add unsolicited FETCH responses, and it sends the UID after the data.
func (s *session) fetch(uids []uint64, items, item string) ([]fetched, error) {
	if len(uids) == 0 {
		return nil, nil
	}
	set := make([]string, len(uids))
	for i, uid := range uids {
		set[i] = strconv.FormatUint(uid, 10)
	}
	resps, err := s.command("UID FETCH " + strings.Join(set, ",") + " (" + items + ")")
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
			out = append(out, fetched{uid, number(sizeRE, attrs), resp})
		}
	}
	return out, nil
}

// fetchBody is fetch for items that arrive as one literal.
func (s *session) fetchBody(uids []uint64, section string) ([]fetched, error) {
	rows, err := s.fetch(uids, "RFC822.SIZE BODY.PEEK"+section, "BODY[")
	return slices.DeleteFunc(rows, func(f fetched) bool { return len(f.literals) != 1 }), err
}

// find returns the newest matches with at least their summary headers.
func (s *session) find(since time.Time, query string, limit int) ([]fetched, bool, error) {
	if strings.ContainsFunc(query, func(r rune) bool { return r > unicode.MaxASCII }) {
		return s.scan(since, query, limit)
	}
	uids, err := s.search(since, query, limit)
	if err != nil {
		return nil, false, err
	}
	rows, err := s.fetchBody(uids, headerPeek)
	slices.SortFunc(rows, newestFirst)
	return rows, false, err
}

// scan finds messages by their decoded text, newest first. Bridge matches the
// raw bytes of a message, so it cannot find words in encoded mail. The bool
// reports that older messages were left out.
func (s *session) scan(since time.Time, query string, limit int) ([]fetched, bool, error) {
	uids, err := s.search(since, "", maxScan+1)
	if err != nil {
		return nil, false, err
	}
	capped := len(uids) > maxScan
	query = squash(query)
	var found []fetched
	for batch := range slices.Chunk(uids[:min(maxScan, len(uids))], 10) {
		rows, err := s.fetchBody(batch, wholeMessage)
		if err != nil {
			return nil, false, err
		}
		slices.SortFunc(rows, newestFirst)
		for _, row := range rows {
			raw := row.literals[0]
			from, subject, _ := summary(raw)
			if !strings.Contains(squash(from+"\n"+subject+"\n"+plainBody(raw)), query) {
				continue
			}
			if found = append(found, row); len(found) == limit {
				return found, false, nil
			}
		}
	}
	return found, capped, nil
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
