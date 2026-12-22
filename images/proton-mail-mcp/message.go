package main

import (
	"bytes"
	"cmp"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"html"
	"io"
	"mime"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/htmlindex"
)

const (
	maxDepth       = 20
	maxStructure   = 64 << 10
	maxAttachments = 50
)

var (
	htmlDropRE = regexp.MustCompile(`(?is)<script.*?</script>|<style.*?</style>`)
	htmlTagRE  = regexp.MustCompile(`(?s)<[^>]+>`)
	spacesRE   = regexp.MustCompile(`[ \t]+`)
	boundaryRE = regexp.MustCompile(`(?i);\s*boundary\s*=\s*(?:"([^"]*)"|([^\s;]+))`)
	charsetRE  = regexp.MustCompile(`(?i);\s*charset\s*=\s*(?:"([^"]*)"|([^\s;]+))`)
	tokenRE    = regexp.MustCompile(`"(?:\\.|[^"\\])*"|[()]|[^\s()"]+`)
)

var words = mime.WordDecoder{CharsetReader: func(charset string, r io.Reader) (io.Reader, error) {
	raw, err := io.ReadAll(r)
	if err != nil {
		return nil, err
	}
	text, ok := toUTF8(raw, charset)
	if !ok {
		return nil, errors.New("unsupported charset")
	}
	return strings.NewReader(text), nil
}}

// toUTF8 reports false when it cannot decode the charset.
func toUTF8(raw []byte, charset string) (string, bool) {
	switch strings.ToLower(charset) {
	case "", "utf-8", "utf8", "us-ascii", "ascii":
		return strings.ToValidUTF8(string(raw), "\uFFFD"), true
	}
	enc, err := htmlindex.Get(charset)
	if err == nil && enc != encoding.Replacement {
		if text, err := enc.NewDecoder().Bytes(raw); err == nil {
			return string(text), true
		}
	}
	return strings.ToValidUTF8(string(raw), "\uFFFD"), false
}

// cleanField decodes a header value and makes it one line of at most limit
// characters. Decoding comes first, because encoded words can hold newlines.
func cleanField(value string, limit int) string {
	if decoded, err := words.DecodeHeader(value); err == nil {
		value = decoded
	}
	value = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, strings.ToValidUTF8(value, "\uFFFD"))
	return truncate(strings.Join(strings.Fields(value), " "), limit)
}

func truncate(value string, limit int) string {
	if runes := []rune(value); len(runes) > limit {
		return string(runes[:limit])
	}
	return value
}

// splitHeader is lenient: it skips malformed lines, so that a bad line cannot
// hide the headers after it. Keys are lower case and the first value wins.
func splitHeader(raw []byte) (map[string]string, []byte) {
	header := map[string]string{}
	key, value := "", ""
	store := func() {
		if _, seen := header[key]; key != "" && !seen {
			header[key] = strings.TrimSpace(value)
		}
	}
	for len(raw) > 0 {
		var line []byte
		line, raw, _ = bytes.Cut(raw, []byte("\n"))
		if len(line) == 0 {
			break
		}
		if line[0] == ' ' || line[0] == '\t' {
			value += string(line)
			continue
		}
		name, rest, ok := strings.Cut(string(line), ":")
		if !ok {
			continue
		}
		store()
		key, value = strings.ToLower(strings.TrimSpace(name)), rest
	}
	store()
	return header, raw
}

func splitParts(body []byte, boundary string) [][]byte {
	var parts [][]byte
	start := -1
	for pos := 0; pos < len(body); {
		end := len(body)
		if i := bytes.IndexByte(body[pos:], '\n'); i >= 0 {
			end = pos + i + 1
		}
		rest, ok := bytes.CutPrefix(bytes.TrimRight(body[pos:end], " \t\n"), []byte("--"+boundary))
		last := string(rest) == "--"
		if ok && (len(rest) == 0 || last) {
			if start >= 0 {
				parts = append(parts, bytes.TrimSuffix(body[start:pos], []byte("\n")))
			}
			if last {
				return parts
			}
			start = end
		}
		pos = end
	}
	if start >= 0 {
		// The fetch limit can cut a message before its last boundary.
		parts = append(parts, body[start:])
	}
	return parts
}

func param(re *regexp.Regexp, value string) string {
	if m := re.FindStringSubmatch(value); m != nil {
		return m[1] + m[2]
	}
	return ""
}

func plainBody(raw []byte) string {
	var plain, htm []string
	collectText(bytes.ReplaceAll(raw, []byte("\r\n"), []byte("\n")), 0, &plain, &htm)
	if len(plain) > 0 {
		return strings.Join(plain, "\n")
	}
	if len(htm) == 0 {
		return "(no plain text body)"
	}
	text := htmlDropRE.ReplaceAllString(htm[0], " ")
	text = htmlTagRE.ReplaceAllString(text, " ")
	return spacesRE.ReplaceAllString(html.UnescapeString(text), " ")
}

func collectText(raw []byte, depth int, plain, htm *[]string) {
	if depth > maxDepth {
		*plain = append(*plain, "[nested parts omitted]")
		return
	}
	header, body := splitHeader(raw)
	contentType := header["content-type"]
	mediaType, _, _ := strings.Cut(strings.ToLower(contentType), ";")
	mediaType = strings.TrimSpace(mediaType)
	if boundary := param(boundaryRE, contentType); boundary != "" && strings.HasPrefix(mediaType, "multipart/") {
		for _, part := range splitParts(body, boundary) {
			collectText(part, depth+1, plain, htm)
		}
		return
	}
	disposition, _, _ := strings.Cut(strings.ToLower(header["content-disposition"]), ";")
	switch {
	case mediaType == "message/rfc822":
		collectText(decodeTransfer(body, header), depth+1, plain, htm)
	case strings.TrimSpace(disposition) == "attachment":
	case mediaType == "text/html":
		*htm = append(*htm, partText(body, header))
	case mediaType == "text/plain", !strings.Contains(mediaType, "/"):
		*plain = append(*plain, partText(body, header))
	}
}

func partText(body []byte, header map[string]string) string {
	charset := param(charsetRE, header["content-type"])
	text, ok := toUTF8(decodeTransfer(body, header), charset)
	if !ok {
		text = "[unsupported charset " + cleanField(charset, 40) + "]\n" + text
	}
	return strings.ReplaceAll(text, "\r\n", "\n")
}

func decodeTransfer(body []byte, header map[string]string) []byte {
	switch strings.ToLower(header["content-transfer-encoding"]) {
	case "base64":
		clean := bytes.Map(func(r rune) rune {
			if r < 0x80 && (unicode.IsLetter(r) || unicode.IsDigit(r) || r == '+' || r == '/') {
				return r
			}
			return -1
		}, body)
		if len(clean)%4 == 1 {
			clean = clean[:len(clean)-1]
		}
		if out, err := base64.RawStdEncoding.DecodeString(string(clean)); err == nil {
			return out
		}
	case "quoted-printable":
		return decodeQuotedPrintable(body)
	}
	return body
}

// decodeQuotedPrintable keeps bad escapes as they are. mime/quotedprintable
// stops at them, and at lines over 4096 bytes.
func decodeQuotedPrintable(body []byte) []byte {
	out := make([]byte, 0, len(body))
	for line := range bytes.Lines(body) {
		text := bytes.TrimRight(line, " \t\n")
		soft := bytes.HasSuffix(text, []byte("="))
		if soft {
			text = text[:len(text)-1]
		}
		out = appendUnescaped(out, text)
		if !soft && bytes.HasSuffix(line, []byte("\n")) {
			out = append(out, '\n')
		}
	}
	return out
}

func appendUnescaped(out, text []byte) []byte {
	for i := 0; i < len(text); i++ {
		if text[i] == '=' && i+2 < len(text) {
			if b, err := hex.DecodeString(string(text[i+1 : i+3])); err == nil {
				out = append(out, b[0])
				i += 2
				continue
			}
		}
		out = append(out, text[i])
	}
	return out
}

// parseStructure parses a BODYSTRUCTURE value into nested []any, string and
// nil values. It ignores the text after the first complete list.
func parseStructure(text string) ([]any, error) {
	if len(text) > maxStructure {
		return nil, errors.New("structure too large")
	}
	var stack [][]any
	for _, token := range tokenRE.FindAllString(text, -1) {
		var value any = token
		switch {
		case token == "(":
			if len(stack) > maxDepth {
				return nil, errors.New("structure too deep")
			}
			stack = append(stack, nil)
			continue
		case len(stack) == 0:
			return nil, errors.New("structure missing")
		case token == ")":
			list := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			if len(stack) == 0 {
				return list, nil
			}
			value = list
		case token == "NIL":
			value = nil
		case token[0] == '"':
			// Bridge writes strings with strconv.Quote.
			unquoted, err := strconv.Unquote(token)
			if err != nil {
				unquoted = token[1 : len(token)-1]
			}
			value = unquoted
		}
		stack[len(stack)-1] = append(stack[len(stack)-1], value)
	}
	return nil, errors.New("structure incomplete")
}

// attachments appends one line for each part that is not plain body text.
func attachments(node []any, out []string) []string {
	if len(node) == 0 || len(out) >= maxAttachments {
		return out
	}
	if _, ok := node[0].([]any); ok {
		for _, child := range node {
			part, ok := child.([]any)
			if !ok {
				break // The subtype ends the list of parts.
			}
			out = attachments(part, out)
		}
		return out
	}
	if len(node) < 7 {
		return out
	}
	contentType := strings.ToLower(asString(node[0]) + "/" + asString(node[1]))
	name, attached := partName(node, contentType)
	if name == "" && !attached && (contentType == "text/plain" || contentType == "text/html") {
		return out
	}
	name = cleanField(name, 1000)
	name = truncate(name[strings.LastIndex(name, "/")+1:], 200)
	size, err := strconv.ParseUint(asString(node[6]), 10, 64)
	if err != nil {
		size = 0
	}
	return append(out, fmt.Sprintf("%s | %s | %d bytes", cmp.Or(name, "(unnamed)"), cleanField(contentType, 100), size))
}

// partName returns the file name of a part, and if it is marked as an
// attachment.
func partName(node []any, contentType string) (name string, attached bool) {
	extension := 7 // Text parts add a line count here, messages add three fields.
	if strings.HasPrefix(contentType, "text/") {
		extension = 8
	} else if contentType == "message/rfc822" {
		extension = 10
	}
	name = listParam(node[2], "name")
	if len(node) <= extension+1 {
		return name, false
	}
	disposition := asList(node[extension+1])
	if len(disposition) < 2 {
		return name, false
	}
	return cmp.Or(listParam(disposition[1], "filename"), name),
		strings.EqualFold(asString(disposition[0]), "attachment")
}

func asString(value any) string {
	if s, ok := value.(string); ok {
		return s
	}
	return ""
}

func asList(value any) []any {
	if list, ok := value.([]any); ok {
		return list
	}
	return nil
}

func listParam(value any, name string) string {
	list := asList(value)
	for i := 0; i+1 < len(list); i += 2 {
		if strings.EqualFold(asString(list[i]), name) {
			return asString(list[i+1])
		}
	}
	return ""
}
