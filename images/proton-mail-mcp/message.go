package main

import (
	"bytes"
	"cmp"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"html"
	"mime"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/htmlindex"
	"golang.org/x/text/encoding/simplifiedchinese"
)

const (
	maxDepth       = 20
	maxStructure   = 64 << 10
	maxAttachments = 50
	maxHeader      = 4000 // Characters of one address header.
)

var (
	// Without \z, unclosed elements make the search take quadratic time.
	htmlDropRE = regexp.MustCompile(`(?is)<script.*?(?:</script>|\z)|<style.*?(?:</style>|\z)`)
	htmlTagRE  = regexp.MustCompile(`(?s)<[^>]+>`)
	spacesRE   = regexp.MustCompile(`[ \t]+`)
	boundaryRE = regexp.MustCompile(`(?i);\s*boundary\s*=\s*(?:"([^"]*)"|([^\s;]+))`)
	charsetRE  = regexp.MustCompile(`(?i);\s*charset\s*=\s*(?:"([^"]*)"|([^\s;]+))`)
	wordRE     = regexp.MustCompile(`=\?([^?\s]+)\?([bBqQ])\?([^?]*)\?=`)
	tokenRE    = regexp.MustCompile(`"(?:\\.|[^"\\])*"|[()]|[^\s()"]+`)
)

// charsetAliases holds names that htmlindex does not know.
var charsetAliases = map[string]string{
	"cp932": "shift_jis", "cp936": "gbk", "ms936": "gbk", "euc-cn": "gbk",
	"cp949": "euc-kr", "cp950": "big5", "eucjp": "euc-jp", "eucjis": "euc-jp",
	"iso-2022-jp-1": "iso-2022-jp", "iso-2022-jp-2": "iso-2022-jp", "iso-2022-jp-3": "iso-2022-jp",
}

// toUTF8 reports false when it cannot decode the charset.
func toUTF8(raw []byte, charset string) (string, bool) {
	name, _, _ := strings.Cut(strings.ToLower(charset), "*") // RFC 2231 allows a language after "*".
	enc := simplifiedchinese.HZGB2312
	switch name {
	case "", "utf-8", "utf8", "utf_8", "us-ascii", "ascii":
		return strings.ToValidUTF8(string(raw), "\uFFFD"), true
	case "hz-gb-2312", "hz":
	default:
		var err error
		if enc, err = htmlindex.Get(cmp.Or(charsetAliases[name], name)); err != nil {
			enc = encoding.Replacement
		}
	}
	if enc != encoding.Replacement {
		if text, err := enc.NewDecoder().Bytes(raw); err == nil {
			return string(text), true
		}
	}
	return strings.ToValidUTF8(string(raw), "\uFFFD"), false
}

// decodeWords decodes RFC 2047 words. It joins the bytes of adjacent words
// before it decodes the charset, because mailers split characters between
// words. mime.WordDecoder decodes each word alone and rejects bad base64.
func decodeWords(value string) string {
	var out strings.Builder
	var raw []byte
	var charset string
	start, pos := 0, 0 // The words in raw are value[start:pos].
	flush := func() {
		text, ok := toUTF8(raw, charset)
		if !ok {
			text = value[start:pos]
		}
		out.WriteString(text)
		raw = nil
	}
	for _, m := range wordRE.FindAllStringSubmatchIndex(value, -1) {
		gap, name, data := value[pos:m[0]], strings.ToLower(value[m[2]:m[3]]), []byte(value[m[6]:m[7]])
		joined := pos > 0 && strings.TrimSpace(gap) == ""
		if !joined || name != charset {
			flush()
			start = m[0]
		}
		if !joined {
			out.WriteString(gap)
		}
		if strings.EqualFold(value[m[4]:m[5]], "b") {
			raw = append(raw, decodeBase64(data)...)
		} else {
			raw = appendUnescaped(raw, bytes.ReplaceAll(data, []byte("_"), []byte(" ")))
		}
		charset, pos = name, m[1]
	}
	flush()
	return out.String() + value[pos:]
}

// cleanField decodes a header value and makes it one line of at most limit
// characters. Decoding comes first, because encoded words can hold newlines.
func cleanField(value string, limit int) string {
	value = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, strings.ToValidUTF8(decodeWords(value), "\uFFFD"))
	return truncate(strings.Join(strings.Fields(value), " "), limit)
}

func truncate(value string, limit int) string {
	if runes := []rune(value); len(runes) > limit {
		return string(runes[:limit])
	}
	return value
}

// splitHeader is lenient: it skips malformed lines, so that a bad line cannot
// hide the headers after it. In a MIME part, a malformed line starts the body,
// because some mailers omit the blank line. Keys are lower case and the first
// value wins.
func splitHeader(raw []byte, part bool) (map[string]string, []byte) {
	header := map[string]string{}
	key := ""
	var value []byte
	store := func() {
		if _, seen := header[key]; key != "" && !seen {
			header[key] = string(bytes.TrimSpace(value))
		}
	}
	for len(raw) > 0 {
		line, rest, _ := bytes.Cut(raw, []byte("\n"))
		if len(line) == 0 {
			raw = rest
			break
		}
		if line[0] == ' ' || line[0] == '\t' {
			value = append(value, line...)
			raw = rest
			continue
		}
		name, text, ok := bytes.Cut(line, []byte(":"))
		if !ok && part {
			break
		}
		raw = rest
		if ok {
			store()
			key, value = strings.ToLower(string(bytes.TrimSpace(name))), bytes.Clone(text)
		}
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

// parseMedia keeps the type when the parameters are malformed.
func parseMedia(value string) (string, map[string]string) {
	media, params, err := mime.ParseMediaType(value)
	if err != nil {
		media, _, _ = strings.Cut(strings.ToLower(value), ";")
		media = strings.TrimSpace(media)
	}
	return media, params
}

// collectFiles returns the attachments of a whole message, decoded.
func collectFiles(raw []byte, depth int, out []file) []file {
	if depth > maxDepth || len(out) >= maxAttachments {
		return out
	}
	header, body := splitHeader(raw, depth > 0)
	mediaType, params := parseMedia(cmp.Or(header["content-type"], "text/plain"))
	if boundary := param(boundaryRE, header["content-type"]); boundary != "" && strings.HasPrefix(mediaType, "multipart/") {
		for _, part := range splitParts(body, boundary) {
			out = collectFiles(part, depth+1, out)
		}
		return out
	}
	disposition, fields := parseMedia(header["content-disposition"])
	name := fileName(cmp.Or(fields["filename"], params["name"]))
	if name == "" && disposition != "attachment" && (mediaType == "text/plain" || mediaType == "text/html") {
		return out
	}
	data := decodeTransfer(body, header)
	if mediaType == "message/rfc822" {
		data = bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n"))
		data = bytes.ReplaceAll(data, []byte("\n"), []byte("\r\n"))
	}
	return append(out, file{name: cmp.Or(name, "attachment"), contentType: cmp.Or(header["content-type"], mediaType), data: data})
}

func collectText(raw []byte, depth int, plain, htm *[]string) {
	if depth > maxDepth {
		*plain = append(*plain, "[nested parts omitted]")
		return
	}
	header, body := splitHeader(raw, depth > 0)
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
		*htm = appendText(*htm, partText(body, header))
	case mediaType == "text/plain", !strings.Contains(mediaType, "/"):
		*plain = appendText(*plain, partText(body, header))
	}
}

// appendText skips blank text, so that an empty plain part cannot hide HTML.
func appendText(list []string, text string) []string {
	if strings.TrimSpace(text) == "" {
		return list
	}
	return append(list, text)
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
		return decodeBase64(body)
	case "quoted-printable":
		return decodeQuotedPrintable(body)
	}
	return body
}

// decodeBase64 skips other characters, and decodes each padded run alone.
func decodeBase64(body []byte) []byte {
	clean := bytes.Map(func(r rune) rune {
		if r < 0x80 && (unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune("+/=", r)) {
			return r
		}
		return -1
	}, body)
	out := []byte{}
	for run := range bytes.SplitSeq(clean, []byte("=")) {
		if len(run)%4 == 1 {
			run = run[:len(run)-1]
		}
		if decoded, err := base64.RawStdEncoding.AppendDecode(out, run); err == nil {
			out = decoded
		}
	}
	return out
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

// attachment is one MIME part that is not plain body text.
type attachment struct {
	part, name, contentType string
	charset, encoding       string
	size                    uint64
}

func (a attachment) String() string {
	return fmt.Sprintf("%s | %s | %d bytes | part %s", cmp.Or(a.name, "(unnamed)"), a.contentType, a.size, a.part)
}

// attachments appends the attachments of a node. The part is its number for
// BODY[part].
func attachments(node []any, part string, out []attachment) []attachment {
	if len(node) == 0 || len(out) >= maxAttachments {
		return out
	}
	if _, ok := node[0].([]any); ok {
		return childAttachments(node, part, out)
	}
	if len(node) < 7 {
		return out
	}
	contentType := strings.ToLower(asString(node[0]) + "/" + asString(node[1]))
	name, attached := partName(node, contentType)
	if name == "" && !attached && (contentType == "text/plain" || contentType == "text/html") {
		return out
	}
	size, err := strconv.ParseUint(asString(node[6]), 10, 64)
	if err != nil {
		size = 0
	}
	return append(out, attachment{
		part: cmp.Or(part, "1"), name: fileName(name), contentType: cleanField(contentType, 100),
		charset: listParam(node[2], "charset"), encoding: asString(node[5]), size: size,
	})
}

func childAttachments(node []any, part string, out []attachment) []attachment {
	end := slices.IndexFunc(node, func(child any) bool { return asList(child) == nil })
	if end < 0 {
		return out
	}
	// Bridge shows an attached mail that has parts as if it were those parts.
	if strings.EqualFold(asString(node[end]), "rfc822") {
		name, _ := extensionName(node, end+1, end+2)
		return append(out, attachment{part: cmp.Or(part, "1"), name: fileName(name), contentType: "message/rfc822"})
	}
	for i, child := range node[:end] {
		number := strconv.Itoa(i + 1)
		if part != "" {
			number = part + "." + number
		}
		out = attachments(asList(child), number, out)
	}
	return out
}

// fileName drops the path from a name.
func fileName(name string) string {
	name = cleanField(name, 1000)
	return truncate(name[strings.LastIndexAny(name, `/\`)+1:], 200)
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
	return extensionName(node, 2, extension+1)
}

func extensionName(node []any, params, disposition int) (name string, attached bool) {
	if len(node) > params {
		name = listParam(node[params], "name")
	}
	if len(node) <= disposition {
		return name, false
	}
	fields := asList(node[disposition])
	if len(fields) < 2 {
		return name, false
	}
	return cmp.Or(listParam(fields[1], "filename"), name), strings.EqualFold(asString(fields[0]), "attachment")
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
