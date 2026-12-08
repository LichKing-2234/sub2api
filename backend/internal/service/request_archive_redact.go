package service

import (
	"bytes"
	"net/http"
	"net/url"
	"strings"
)

// Fork-only (LichKing-2234/sub2api): secret redaction for the request archive.
//
// The archive keeps full requests, so redaction targets credentials only: known
// API key / token formats, private key blocks, JWTs, bearer tokens, "password=…"
// style assignments and passwords embedded in URLs. UUIDs, hashes, URLs and
// base64 payloads are left alone because they carry identifiers the analysis needs.
//
// It is a single scanner over the raw bytes (no regular expressions, no JSON
// decoding): marker search with bytes.Index, then a short hand-written check per
// hit. Replacements never contain quotes or backslashes and values stop at a
// backslash, so a JSON document stays valid JSON.

const requestArchiveRedacted = "[REDACTED]"

type requestArchiveSpan struct {
	start, end int
	repl       string
}

type requestArchivePrefixRule struct {
	prefix           string
	minTail, maxTail int // maxTail 0 = unbounded
	tail             func(byte) bool
	repl             string
}

func archiveAlnum(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}
func archiveWordByte(c byte) bool   { return c == '_' || archiveAlnum(c) }
func archiveKeyChar(c byte) bool    { return archiveWordByte(c) || c == '-' }
func archiveUpperAlnum(c byte) bool { return c >= '0' && c <= '9' || c >= 'A' && c <= 'Z' }
func archiveTokenChar(c byte) bool {
	return archiveKeyChar(c) || c == '.' || c == '~' || c == '+' || c == '/' || c == '='
}

var requestArchivePrefixRules = []requestArchivePrefixRule{
	{prefix: "sk-", minTail: 20, tail: archiveKeyChar, repl: "[REDACTED:api_key]"},
	{prefix: "sk_live_", minTail: 16, tail: archiveAlnum, repl: "[REDACTED:api_key]"},
	{prefix: "sk_test_", minTail: 16, tail: archiveAlnum, repl: "[REDACTED:api_key]"},
	{prefix: "rk_live_", minTail: 16, tail: archiveAlnum, repl: "[REDACTED:api_key]"},
	{prefix: "rk_test_", minTail: 16, tail: archiveAlnum, repl: "[REDACTED:api_key]"},
	{prefix: "AKIA", minTail: 16, maxTail: 16, tail: archiveUpperAlnum, repl: "[REDACTED:aws_access_key]"},
	{prefix: "ASIA", minTail: 16, maxTail: 16, tail: archiveUpperAlnum, repl: "[REDACTED:aws_access_key]"},
	{prefix: "ghp_", minTail: 36, tail: archiveAlnum, repl: "[REDACTED:github_token]"},
	{prefix: "gho_", minTail: 36, tail: archiveAlnum, repl: "[REDACTED:github_token]"},
	{prefix: "ghu_", minTail: 36, tail: archiveAlnum, repl: "[REDACTED:github_token]"},
	{prefix: "ghs_", minTail: 36, tail: archiveAlnum, repl: "[REDACTED:github_token]"},
	{prefix: "ghr_", minTail: 36, tail: archiveAlnum, repl: "[REDACTED:github_token]"},
	{prefix: "github_pat_", minTail: 22, tail: archiveWordByte, repl: "[REDACTED:github_token]"},
	{prefix: "glpat-", minTail: 20, tail: archiveKeyChar, repl: "[REDACTED:gitlab_token]"},
	{prefix: "xoxa-", minTail: 10, tail: archiveKeyChar, repl: "[REDACTED:slack_token]"},
	{prefix: "xoxb-", minTail: 10, tail: archiveKeyChar, repl: "[REDACTED:slack_token]"},
	{prefix: "xoxp-", minTail: 10, tail: archiveKeyChar, repl: "[REDACTED:slack_token]"},
	{prefix: "xoxo-", minTail: 10, tail: archiveKeyChar, repl: "[REDACTED:slack_token]"},
	{prefix: "xoxs-", minTail: 10, tail: archiveKeyChar, repl: "[REDACTED:slack_token]"},
	{prefix: "xoxr-", minTail: 10, tail: archiveKeyChar, repl: "[REDACTED:slack_token]"},
	{prefix: "AIza", minTail: 35, maxTail: 35, tail: archiveKeyChar, repl: "[REDACTED:google_api_key]"},
}

// Lower-case keywords whose assigned value is redacted: password=…, "api_key": "…".
var requestArchiveAssignKeywords = []string{
	"password", "passwd", "pwd", "client_secret", "client-secret", "secret_key", "secret-key", "secret",
	"api_key", "api-key", "apikey", "access_token", "access-token", "auth_token", "auth-token",
	"refresh_token", "refresh-token", "private_key", "private-key",
}

var requestArchivePlaceholderWords = map[string]bool{
	"string": true, "str": true, "number": true, "int": true, "integer": true,
	"boolean": true, "bool": true, "none": true, "null": true, "nil": true,
	"undefined": true, "true": true, "false": true, "required": true, "optional": true,
	"redacted": true, "example": true, "changeme": true,
}

// requestArchiveLooksLikePlaceholder keeps values that are clearly not secrets:
// type names, references to variables or env lookups, and already-masked values.
func requestArchiveLooksLikePlaceholder(value string) bool {
	v := strings.TrimSpace(value)
	if v == "" {
		return true
	}
	lower := strings.ToLower(v)
	if requestArchivePlaceholderWords[lower] {
		return true
	}
	switch v[0] {
	case '$', '%', '*', '#', '&', '@', '!', '?':
		return true
	}
	for _, prefix := range []string{"os.", "process.env", "env.", "getenv", "config.", "settings.", "self.", "this.", "cfg.", "[redacted"} {
		if strings.HasPrefix(lower, prefix) {
			return true
		}
	}
	return strings.Trim(lower, "*x.•-_") == ""
}

// archiveBoundaryBefore reports whether a token may start at i: start of input,
// a non-word byte, or a JSON escape such as \n right before it.
func archiveBoundaryBefore(b []byte, i int) bool {
	if i <= 0 || !archiveWordByte(b[i-1]) {
		return true
	}
	c := b[i-1]
	return i >= 2 && b[i-2] == '\\' && (c == 'n' || c == 't' || c == 'r' || c == 'b' || c == 'f')
}

func archiveHasPrefix(b []byte, prefix string) bool {
	if len(b) < len(prefix) {
		return false
	}
	for i := 0; i < len(prefix); i++ {
		if b[i] != prefix[i] {
			return false
		}
	}
	return true
}

func archiveEqualFoldASCII(b []byte, lower string) bool {
	if len(b) != len(lower) {
		return false
	}
	for i := 0; i < len(b); i++ {
		c := b[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		if c != lower[i] {
			return false
		}
	}
	return true
}

// redactRequestArchiveBytes returns b with credentials replaced (b itself when
// nothing matched) and the number of replacements. One left-to-right pass.
func redactRequestArchiveBytes(b []byte) ([]byte, int) {
	var spans []requestArchiveSpan
	for i := 0; i < len(b); i++ {
		var sp requestArchiveSpan
		ok := false
		switch b[i] {
		case 's', 'r', 'A', 'g', 'x':
			sp, ok = archiveMatchPrefixToken(b, i)
		case 'e':
			sp, ok = archiveMatchJWT(b, i)
		case 'B', 'b':
			sp, ok = archiveMatchBearer(b, i)
		case '-':
			sp, ok = archiveMatchPrivateKey(b, i)
		case ':':
			if i+2 < len(b) && b[i+1] == '/' && b[i+2] == '/' {
				sp, ok = archiveMatchURLPassword(b, i)
			} else {
				sp, ok = archiveMatchAssignment(b, i)
			}
		case '=':
			sp, ok = archiveMatchAssignment(b, i)
		}
		if ok {
			spans = append(spans, sp)
			i = sp.end - 1
		}
	}
	if len(spans) == 0 {
		return b, 0
	}
	out := make([]byte, 0, len(b))
	last := 0
	for _, sp := range spans {
		out = append(out, b[last:sp.start]...)
		out = append(out, sp.repl...)
		last = sp.end
	}
	return append(out, b[last:]...), len(spans)
}

func archiveMatchPrefixToken(b []byte, i int) (requestArchiveSpan, bool) {
	if !archiveBoundaryBefore(b, i) {
		return requestArchiveSpan{}, false
	}
	for _, rule := range requestArchivePrefixRules {
		if rule.prefix[0] != b[i] || !archiveHasPrefix(b[i:], rule.prefix) {
			continue
		}
		j := i + len(rule.prefix)
		k := j
		for k < len(b) && rule.tail(b[k]) {
			k++
		}
		n := k - j
		if n < rule.minTail || (rule.maxTail > 0 && n != rule.maxTail) {
			continue
		}
		return requestArchiveSpan{start: i, end: k, repl: rule.repl}, true
	}
	return requestArchiveSpan{}, false
}

// archiveMatchJWT matches header.payload.signature starting with "eyJ".
func archiveMatchJWT(b []byte, i int) (requestArchiveSpan, bool) {
	if !archiveHasPrefix(b[i:], "eyJ") || !archiveBoundaryBefore(b, i) {
		return requestArchiveSpan{}, false
	}
	k := i
	for part := 0; part < 3; part++ {
		start := k
		for k < len(b) && archiveKeyChar(b[k]) {
			k++
		}
		if k-start < 8 {
			return requestArchiveSpan{}, false
		}
		if part < 2 {
			if k >= len(b) || b[k] != '.' {
				return requestArchiveSpan{}, false
			}
			k++
		}
	}
	return requestArchiveSpan{start: i, end: k, repl: "[REDACTED:jwt]"}, true
}

// archiveMatchBearer keeps "Bearer " and replaces the token after it.
func archiveMatchBearer(b []byte, i int) (requestArchiveSpan, bool) {
	if len(b)-i < 8 || !archiveEqualFoldASCII(b[i:i+6], "bearer") || !archiveBoundaryBefore(b, i) {
		return requestArchiveSpan{}, false
	}
	j := i + 6
	if b[j] != ' ' && b[j] != '\t' {
		return requestArchiveSpan{}, false
	}
	for j < len(b) && (b[j] == ' ' || b[j] == '\t') {
		j++
	}
	k := j
	for k < len(b) && archiveTokenChar(b[k]) {
		k++
	}
	if k-j < 16 {
		return requestArchiveSpan{}, false
	}
	return requestArchiveSpan{start: j, end: k, repl: requestArchiveRedacted}, true
}

// archiveMatchPrivateKey replaces a whole PEM private key block that lies inside
// one string (no unescaped quote in between, so JSON structure is untouched).
func archiveMatchPrivateKey(b []byte, i int) (requestArchiveSpan, bool) {
	if !archiveHasPrefix(b[i:], "-----BEGIN ") {
		return requestArchiveSpan{}, false
	}
	headEnd := min(len(b), i+96)
	if bytes.Index(b[i:headEnd], []byte("PRIVATE KEY-----")) < 0 {
		return requestArchiveSpan{}, false
	}
	limit := min(len(b), i+64<<10)
	e := bytes.Index(b[i+11:limit], []byte("-----END "))
	if e < 0 {
		return requestArchiveSpan{}, false
	}
	e += i + 11
	f := bytes.Index(b[e:min(limit, e+96)], []byte("KEY-----"))
	if f < 0 {
		return requestArchiveSpan{}, false
	}
	end := e + f + len("KEY-----")
	for k := i; k < end; k++ {
		if b[k] == '"' && (k == 0 || b[k-1] != '\\') {
			return requestArchiveSpan{}, false
		}
	}
	return requestArchiveSpan{start: i, end: end, repl: "[REDACTED:private_key]"}, true
}

// archiveMatchURLPassword replaces the password in scheme://user:password@host.
func archiveMatchURLPassword(b []byte, i int) (requestArchiveSpan, bool) {
	if i == 0 || !archiveAlnum(b[i-1]) {
		return requestArchiveSpan{}, false
	}
	stop := func(c byte) bool {
		return c == '/' || c == '@' || c == ' ' || c == '\t' || c == '\n' || c == '\r' ||
			c == '"' || c == '\'' || c == '\\' || c == '<' || c == '>'
	}
	j := i + 3
	u := j
	for u < len(b) && u-j < 128 && !stop(b[u]) && b[u] != ':' {
		u++
	}
	if u == j || u >= len(b) || b[u] != ':' {
		return requestArchiveSpan{}, false
	}
	p := u + 1
	q := p
	for q < len(b) && q-p < 256 && !stop(b[q]) {
		q++
	}
	if q == p || q >= len(b) || b[q] != '@' || requestArchiveLooksLikePlaceholder(string(b[p:q])) {
		return requestArchiveSpan{}, false
	}
	return requestArchiveSpan{start: p, end: q, repl: requestArchiveRedacted}, true
}

func archiveValueChar(c byte) bool {
	switch c {
	case ' ', '\t', '\n', '\r', '"', '\'', '\\', ',', ';', '{', '}', '(', ')', '[', ']', '<', '>', '`':
		return false
	}
	return true
}

// archiveMatchAssignment handles `password=…`, `secret: …`, `"api_key": "…"` and
// `API_KEY := "…"`; b[i] is ':' or '='. The span covers only the value.
func archiveMatchAssignment(b []byte, i int) (requestArchiveSpan, bool) {
	none := requestArchiveSpan{}
	opEnd := i + 1
	if b[i] == '=' {
		if opEnd < len(b) && (b[opEnd] == '=' || b[opEnd] == '>') {
			return none, false
		}
		if i > 0 && (b[i-1] == '=' || b[i-1] == '!' || b[i-1] == '<' || b[i-1] == '>' || b[i-1] == ':') {
			return none, false
		}
	} else if opEnd < len(b) && b[opEnd] == '=' {
		opEnd++
	}

	// Key: optional closing quote (" ' or \"), then up to 40 word bytes.
	k := i - 1
	for k >= 0 && (b[k] == ' ' || b[k] == '\t') {
		k--
	}
	if k >= 0 && (b[k] == '"' || b[k] == '\'') {
		k--
		if k >= 0 && b[k] == '\\' {
			k--
		}
	}
	keyEnd := k + 1
	for k >= 0 && keyEnd-k <= 40 && archiveKeyChar(b[k]) {
		k--
	}
	keyStart := k + 1
	if keyEnd-keyStart < 3 || keyEnd-keyStart > 40 {
		return none, false
	}
	switch b[keyEnd-1] | 0x20 { // cheap reject: every keyword ends in d, t, y or n
	case 'd', 't', 'y', 'n':
	default:
		return none, false
	}
	var buf [40]byte
	key := buf[:keyEnd-keyStart]
	for x := range key {
		c := b[keyStart+x]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		key[x] = c
	}
	if !archiveIsSecretKey(key) {
		return none, false
	}

	// Value: optional opening quote (" ' \" or \'), then value bytes.
	j := opEnd
	for j < len(b) && (b[j] == ' ' || b[j] == '\t') {
		j++
	}
	if j+1 < len(b) && b[j] == '\\' && (b[j+1] == '"' || b[j+1] == '\'') {
		j += 2
	} else if j < len(b) && (b[j] == '"' || b[j] == '\'') {
		j++
	}
	end := j
	for end < len(b) && end-j < 512 && archiveValueChar(b[end]) {
		end++
	}
	if end-j < 6 || requestArchiveLooksLikePlaceholder(string(b[j:end])) {
		return none, false
	}
	return requestArchiveSpan{start: j, end: end, repl: requestArchiveRedacted}, true
}

func archiveIsSecretKey(key []byte) bool {
	for _, kw := range requestArchiveAssignKeywords {
		if len(key) < len(kw) || string(key[len(key)-len(kw):]) != kw {
			continue
		}
		if len(key) == len(kw) {
			return true
		}
		if sep := key[len(key)-len(kw)-1]; sep == '_' || sep == '-' {
			return true
		}
	}
	return false
}

// redactRequestArchiveText redacts credentials in free text.
func redactRequestArchiveText(text string) (string, int) {
	if text == "" {
		return text, 0
	}
	out, n := redactRequestArchiveBytes([]byte(text))
	if n == 0 {
		return text, 0
	}
	return string(out), n
}

// redactRequestArchiveJSON redacts credentials inside a JSON document. The scanner
// never touches quotes or escapes, so the result is still valid JSON; a body with
// nothing to redact is returned as-is (same slice).
func redactRequestArchiveJSON(body []byte) ([]byte, int) {
	return redactRequestArchiveBytes(body)
}

var requestArchiveSensitiveHeaders = map[string]bool{
	"authorization":        true,
	"proxy-authorization":  true,
	"cookie":               true,
	"set-cookie":           true,
	"x-api-key":            true,
	"api-key":              true,
	"x-goog-api-key":       true,
	"anthropic-api-key":    true,
	"openai-api-key":       true,
	"x-amz-security-token": true,
}

// redactRequestArchiveHeaders copies headers, masking credential headers.
func redactRequestArchiveHeaders(header http.Header) (map[string][]string, int) {
	out := make(map[string][]string, len(header))
	total := 0
	for name, values := range header {
		lower := strings.ToLower(name)
		sensitive := requestArchiveSensitiveHeaders[lower] ||
			strings.Contains(lower, "token") || strings.Contains(lower, "secret") ||
			strings.Contains(lower, "password") || strings.Contains(lower, "api-key") ||
			strings.Contains(lower, "apikey") || strings.Contains(lower, "cookie")
		copied := make([]string, len(values))
		for i, value := range values {
			if sensitive && value != "" {
				copied[i] = requestArchiveRedacted
				total++
				continue
			}
			redacted, n := redactRequestArchiveText(value)
			copied[i] = redacted
			total += n
		}
		out[name] = copied
	}
	return out, total
}

var requestArchiveSensitiveQueryKeys = map[string]bool{
	"key": true, "api_key": true, "apikey": true, "api-key": true, "token": true,
	"access_token": true, "auth": true, "authorization": true, "secret": true,
	"password": true, "pwd": true, "sig": true, "signature": true, "x-goog-api-key": true,
}

// redactRequestArchiveQuery masks credential query parameters (Gemini sends ?key=).
func redactRequestArchiveQuery(rawQuery string) (string, int) {
	if rawQuery == "" {
		return "", 0
	}
	values, err := url.ParseQuery(rawQuery)
	if err != nil {
		return redactRequestArchiveText(rawQuery)
	}
	total := 0
	for key, list := range values {
		if !requestArchiveSensitiveQueryKeys[strings.ToLower(key)] {
			continue
		}
		for i := range list {
			if list[i] != "" {
				list[i] = requestArchiveRedacted
				total++
			}
		}
	}
	if total == 0 {
		return rawQuery, 0
	}
	return values.Encode(), total
}
