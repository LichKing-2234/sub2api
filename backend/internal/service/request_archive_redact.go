package service

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
)

// Fork-only (LichKing-2234/sub2api): secret redaction for the request archive.
//
// The archive keeps full requests, so redaction targets credentials only: known
// API key / token formats, private key blocks, JWTs, bearer tokens, "password=…"
// style assignments and passwords embedded in URLs. It deliberately leaves UUIDs,
// hashes, URLs and base64 payloads alone (unlike the 240-rune moderation excerpt
// rules) because those carry the identifiers the analysis needs.
//
// JSON bodies are rewritten string literal by string literal: only literals that
// contain a marker are decoded, redacted and re-encoded, everything else stays
// byte-identical and the document stays valid JSON.

const requestArchiveRedacted = "[REDACTED]"

type requestArchiveSecretRule struct {
	// markers are lower-case substrings; the pattern only runs on text containing one.
	markers []string
	re      *regexp.Regexp
	// repl is used with ReplaceAllString; replace, when set, wins.
	repl    string
	replace func(match []string) (string, bool)
}

var requestArchiveSecretRules = []requestArchiveSecretRule{
	{
		markers: []string{"private key-----"},
		re:      regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----[\s\S]*?-----END [A-Z0-9 ]*PRIVATE KEY-----`),
		repl:    "[REDACTED:private_key]",
	},
	{
		markers: []string{"eyj"},
		re:      regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{8,}\.eyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}`),
		repl:    "[REDACTED:jwt]",
	},
	{
		markers: []string{"bearer"},
		re:      regexp.MustCompile(`(?i)\b(bearer\s+)[A-Za-z0-9._~+/=-]{16,}`),
		repl:    "${1}" + requestArchiveRedacted,
	},
	{
		markers: []string{"sk-"},
		re:      regexp.MustCompile(`\bsk-(?:proj-|ant-|svcacct-|admin-)?[A-Za-z0-9_-]{20,}`),
		repl:    "[REDACTED:api_key]",
	},
	{
		markers: []string{"_live_", "_test_"},
		re:      regexp.MustCompile(`\b(?:sk|rk)_(?:live|test)_[A-Za-z0-9]{16,}`),
		repl:    "[REDACTED:api_key]",
	},
	{
		markers: []string{"akia", "asia"},
		re:      regexp.MustCompile(`\b(?:AKIA|ASIA)[0-9A-Z]{16}\b`),
		repl:    "[REDACTED:aws_access_key]",
	},
	{
		markers: []string{"ghp_", "gho_", "ghu_", "ghs_", "ghr_", "github_pat_"},
		re:      regexp.MustCompile(`\b(?:(?:ghp|gho|ghu|ghs|ghr)_[A-Za-z0-9]{36,}|github_pat_[A-Za-z0-9_]{22,})`),
		repl:    "[REDACTED:github_token]",
	},
	{
		markers: []string{"glpat-"},
		re:      regexp.MustCompile(`\bglpat-[A-Za-z0-9_-]{20,}`),
		repl:    "[REDACTED:gitlab_token]",
	},
	{
		markers: []string{"xox"},
		re:      regexp.MustCompile(`\bxox[abposr]-[A-Za-z0-9-]{10,}`),
		repl:    "[REDACTED:slack_token]",
	},
	{
		markers: []string{"aiza"},
		re:      regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{35}`),
		repl:    "[REDACTED:google_api_key]",
	},
	{
		markers: []string{
			"password", "passwd", "pwd", "secret", "api_key", "api-key", "apikey",
			"access_token", "access-token", "auth_token", "auth-token",
			"refresh_token", "refresh-token", "private_key", "private-key",
		},
		re: regexp.MustCompile(`(?i)\b(password|passwd|pwd|client[_-]?secret|secret[_-]?key|secret|api[_-]?key|apikey|access[_-]?token|auth[_-]?token|refresh[_-]?token|private[_-]?key)(["']?\s*[:=]\s*)(["']?)([^"'\s,;{}()\[\]<>]{6,})`),
		replace: func(m []string) (string, bool) {
			if requestArchiveLooksLikePlaceholder(m[4]) {
				return m[0], false
			}
			return m[1] + m[2] + m[3] + requestArchiveRedacted, true
		},
	},
	{
		markers: []string{"://"},
		re:      regexp.MustCompile(`(?i)\b([a-z][a-z0-9+.-]*://[^/\s:@"']+:)([^/\s@"']+)(@)`),
		replace: func(m []string) (string, bool) {
			if requestArchiveLooksLikePlaceholder(m[2]) {
				return m[0], false
			}
			return m[1] + requestArchiveRedacted + m[3], true
		},
	},
}

// requestArchiveSecretMarkers is the de-duplicated set of all rule markers.
var requestArchiveSecretMarkers = func() [][]byte {
	seen := map[string]bool{}
	var out [][]byte
	for _, rule := range requestArchiveSecretRules {
		for _, marker := range rule.markers {
			if !seen[marker] {
				seen[marker] = true
				out = append(out, []byte(marker))
			}
		}
	}
	return out
}()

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

// redactRequestArchiveText applies every rule whose marker appears in text.
func redactRequestArchiveText(text string) (string, int) {
	if text == "" {
		return text, 0
	}
	lower := strings.ToLower(text)
	total := 0
	for _, rule := range requestArchiveSecretRules {
		if !requestArchiveContainsAny(lower, rule.markers) {
			continue
		}
		if rule.markers[0] == "://" && !strings.Contains(text, "@") {
			continue
		}
		count := 0
		if rule.replace != nil {
			text = rule.re.ReplaceAllStringFunc(text, func(match string) string {
				sub := rule.re.FindStringSubmatch(match)
				if sub == nil {
					return match
				}
				out, changed := rule.replace(sub)
				if changed {
					count++
				}
				return out
			})
		} else {
			count = len(rule.re.FindAllStringIndex(text, -1))
			if count > 0 {
				text = rule.re.ReplaceAllString(text, rule.repl)
			}
		}
		if count > 0 {
			total += count
			lower = strings.ToLower(text)
		}
	}
	return text, total
}

func requestArchiveContainsAny(lower string, markers []string) bool {
	for _, marker := range markers {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

// redactRequestArchiveJSON redacts secrets inside the string literals of a valid
// JSON document. Literals without a marker are copied verbatim.
func redactRequestArchiveJSON(body []byte) ([]byte, int) {
	if len(body) == 0 {
		return body, 0
	}
	// ASCII-only lowering keeps byte offsets aligned with body (markers are ASCII;
	// bytes.ToLower may change the length of some multi-byte characters).
	lower := requestArchiveASCIILower(body)
	var hits []int
	for _, marker := range requestArchiveSecretMarkers {
		for offset := 0; ; {
			idx := bytes.Index(lower[offset:], marker)
			if idx < 0 {
				break
			}
			hits = append(hits, offset+idx)
			offset += idx + len(marker)
		}
	}
	if len(hits) == 0 {
		return body, 0
	}
	sort.Ints(hits)

	var out *bytes.Buffer
	copied := 0
	total := 0
	next := 0
	for i := 0; i < len(body) && next < len(hits); {
		if body[i] != '"' {
			i++
			continue
		}
		end := requestArchiveStringEnd(body, i)
		if end < 0 {
			break
		}
		for next < len(hits) && hits[next] < i {
			next++
		}
		if next < len(hits) && hits[next] <= end {
			if replaced, n := redactRequestArchiveJSONLiteral(body[i : end+1]); n > 0 {
				if out == nil {
					out = bytes.NewBuffer(make([]byte, 0, len(body)))
				}
				out.Write(body[copied:i])
				out.Write(replaced)
				copied = end + 1
				total += n
			}
		}
		i = end + 1
	}
	if out == nil {
		return body, 0
	}
	out.Write(body[copied:])
	return out.Bytes(), total
}

func requestArchiveASCIILower(b []byte) []byte {
	out := make([]byte, len(b))
	for i, ch := range b {
		if ch >= 'A' && ch <= 'Z' {
			ch += 'a' - 'A'
		}
		out[i] = ch
	}
	return out
}

// requestArchiveStringEnd returns the index of the closing quote of the JSON
// string literal starting at start, or -1.
func requestArchiveStringEnd(body []byte, start int) int {
	for j := start + 1; j < len(body); j++ {
		switch body[j] {
		case '\\':
			j++
		case '"':
			return j
		}
	}
	return -1
}

func redactRequestArchiveJSONLiteral(literal []byte) ([]byte, int) {
	var value string
	if err := json.Unmarshal(literal, &value); err != nil {
		return nil, 0
	}
	redacted, n := redactRequestArchiveText(value)
	if n == 0 {
		return nil, 0
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(redacted); err != nil {
		return nil, 0
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), n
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
