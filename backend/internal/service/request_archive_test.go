//go:build unit

package service

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"
	"github.com/stretchr/testify/require"
)

type archiveMemSettingRepo struct {
	mu   sync.Mutex
	data map[string]string
}

func newArchiveMemSettingRepo() *archiveMemSettingRepo {
	return &archiveMemSettingRepo{data: map[string]string{}}
}

func (r *archiveMemSettingRepo) Get(_ context.Context, key string) (*Setting, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return &Setting{Key: key, Value: r.data[key]}, nil
}
func (r *archiveMemSettingRepo) GetValue(_ context.Context, key string) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.data[key], nil
}
func (r *archiveMemSettingRepo) Set(_ context.Context, key, value string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.data[key] = value
	return nil
}
func (r *archiveMemSettingRepo) GetMultiple(_ context.Context, keys []string) (map[string]string, error) {
	out := map[string]string{}
	for _, k := range keys {
		v, _ := r.GetValue(context.Background(), k)
		out[k] = v
	}
	return out, nil
}
func (r *archiveMemSettingRepo) SetMultiple(_ context.Context, settings map[string]string) error {
	for k, v := range settings {
		_ = r.Set(context.Background(), k, v)
	}
	return nil
}
func (r *archiveMemSettingRepo) GetAll(_ context.Context) (map[string]string, error) {
	return r.GetMultiple(context.Background(), nil)
}
func (r *archiveMemSettingRepo) Delete(_ context.Context, key string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.data, key)
	return nil
}

type archiveFakeStore struct {
	mu      sync.Mutex
	objects map[string][]byte
	failPut bool
}

func newArchiveFakeStore() *archiveFakeStore { return &archiveFakeStore{objects: map[string][]byte{}} }

func (f *archiveFakeStore) PutObject(_ context.Context, key string, body []byte, _ string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failPut {
		return context.DeadlineExceeded
	}
	f.objects[key] = append([]byte(nil), body...)
	return nil
}
func (f *archiveFakeStore) ListPrefixes(_ context.Context, prefix string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	seen := map[string]bool{}
	for key := range f.objects {
		if rest, ok := strings.CutPrefix(key, prefix); ok {
			if i := strings.Index(rest, "/"); i >= 0 {
				seen[prefix+rest[:i+1]] = true
			}
		}
	}
	var out []string
	for p := range seen {
		out = append(out, p)
	}
	sort.Strings(out)
	return out, nil
}
func (f *archiveFakeStore) ListKeys(_ context.Context, prefix string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for key := range f.objects {
		if strings.HasPrefix(key, prefix) {
			out = append(out, key)
		}
	}
	sort.Strings(out)
	return out, nil
}
func (f *archiveFakeStore) DeleteKey(_ context.Context, key string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.objects, key)
	return nil
}
func (f *archiveFakeStore) HeadBucket(context.Context) error { return nil }

func (f *archiveFakeStore) keys() []string {
	keys, _ := f.ListKeys(context.Background(), "")
	return keys
}

// newActiveArchiveService returns a started service writing to store through
// explicit (non-reused) credentials; the nil encryptor keeps the secret as-is.
func newActiveArchiveService(t *testing.T, store *archiveFakeStore, mutate func(*RequestArchiveSettings), before ...func(*RequestArchiveService)) *RequestArchiveService {
	t.Helper()
	svc := newArchiveServiceWithSettings(t, store, mutate, before...)
	require.True(t, svc.Active())
	return svc
}

func newArchiveServiceWithSettings(t *testing.T, store *archiveFakeStore, mutate func(*RequestArchiveSettings), before ...func(*RequestArchiveService)) *RequestArchiveService {
	t.Helper()
	settings := DefaultRequestArchiveSettings()
	settings.ReuseBackupS3 = false
	settings.Bucket, settings.AccessKeyID, settings.SecretAccessKey = "bucket", "ak", "sk"
	if mutate != nil {
		mutate(&settings)
	}
	raw, err := json.Marshal(settings)
	require.NoError(t, err)
	repo := newArchiveMemSettingRepo()
	require.NoError(t, repo.Set(context.Background(), settingKeyRequestArchiveConfig, string(raw)))
	svc := NewRequestArchiveService(repo, nil, nil, func(context.Context, *BackupS3Config) (RequestArchiveObjectStore, error) {
		return store, nil
	})
	for _, fn := range before {
		fn(svc)
	}
	svc.Start()
	t.Cleanup(svc.Stop)
	return svc
}

func decodeArchiveObject(t *testing.T, data []byte) []map[string]any {
	t.Helper()
	dec, err := zstd.NewReader(bytes.NewReader(data))
	require.NoError(t, err)
	defer dec.Close()
	var out []map[string]any
	scanner := bufio.NewScanner(dec)
	scanner.Buffer(make([]byte, 1<<20), 128<<20)
	for scanner.Scan() {
		var rec map[string]any
		require.NoError(t, json.Unmarshal(scanner.Bytes(), &rec), "every line must be one JSON object")
		out = append(out, rec)
	}
	require.NoError(t, scanner.Err())
	return out
}

func newTestArchiveHeader() http.Header {
	h := http.Header{}
	h.Set("User-Agent", "codex_cli_rs/0.170.0 (Mac OS 26.1; arm64) Apple_Terminal/470")
	h.Set("Originator", "codex_cli_rs")
	h.Set("Content-Type", "application/json")
	h.Set("Authorization", "Bearer sk-live-should-never-be-archived-123456")
	return h
}

var _ = time.Second

func TestRedactRequestArchiveJSONOnlyTouchesSecrets(t *testing.T) {
	body := []byte(`{"model":"gpt-5","id":"0b8f3e2a-1c4d-4e5f-9a6b-7c8d9e0f1a2b","input":[{"type":"message","role":"user",` +
		`"content":[{"type":"input_text","text":"use key sk-proj-abcdefghijklmnopqrstuvwx and see https://example.com/x"}]}],` +
		`"note":"password = os.environ[\"DB_PASSWORD\"]","cfg":"password=hunter2secret"}`)
	out, n := redactRequestArchiveJSON(body)
	require.Equal(t, 2, n)
	require.True(t, json.Valid(out))
	s := string(out)
	require.NotContains(t, s, "sk-proj-abcdefghijklmnopqrstuvwx")
	require.NotContains(t, s, "hunter2secret")
	require.Contains(t, s, "[REDACTED:api_key]")
	require.Contains(t, s, `0b8f3e2a-1c4d-4e5f-9a6b-7c8d9e0f1a2b`, "UUIDs are identifiers, not secrets")
	require.Contains(t, s, "https://example.com/x")
	require.Contains(t, s, `os.environ[\"DB_PASSWORD\"]`, "references to env vars are kept")

	clean := []byte(`{"model":"gpt-5","input":"hello"}`)
	same, n := redactRequestArchiveJSON(clean)
	require.Zero(t, n)
	require.Equal(t, &clean[0], &same[0], "a body without markers is returned as-is")
}

func TestRedactRequestArchiveHeadersAndQuery(t *testing.T) {
	headers, n := redactRequestArchiveHeaders(newTestArchiveHeader())
	require.Equal(t, 1, n)
	require.Equal(t, []string{requestArchiveRedacted}, headers["Authorization"])
	require.Contains(t, headers["User-Agent"][0], "codex_cli_rs/0.170.0")

	query, n := redactRequestArchiveQuery("alt=sse&key=AIzaSyA-secret-value")
	require.Equal(t, 1, n)
	require.Contains(t, query, "alt=sse")
	require.NotContains(t, query, "AIzaSyA-secret-value")

	text, n := redactRequestArchiveText("git clone https://bob:ghp_s3cretTokenValue123@github.com/x/y.git")
	require.Equal(t, 1, n)
	require.NotContains(t, text, "ghp_s3cretTokenValue123")
	require.Contains(t, text, "https://bob:[REDACTED]@github.com/x/y.git")
}

func TestRedactRequestArchiveTextCases(t *testing.T) {
	jwt := "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.dozjgNryP4J3jVmNHl0w5N_XgL0n3I9PlFUP0THsR8U"
	cases := []struct{ in, want string }{
		{`token ` + jwt + ` end`, `token [REDACTED:jwt] end`},
		{`Authorization: Bearer abcdefghijklmnop1234`, `Authorization: Bearer [REDACTED]`},
		{`{"api_key": "abc123def456"}`, `{"api_key": "[REDACTED]"}`},
		{`apiKey := "abcdef123456"`, `apiKey := "[REDACTED]"`},
		{`DB_PASSWORD=Sup3rSecret!`, `DB_PASSWORD=[REDACTED]`},
		{`if password == "hunter2xyz" {`, `if password == "hunter2xyz" {`},
		{`password: string`, `password: string`},
		{`secret = os.getenv("X")`, `secret = os.getenv("X")`},
		{`desk-1234567890abcdefghijklmn`, `desk-1234567890abcdefghijklmn`},
		{`aws AKIAABCDEFGHIJKLMNOP ok`, `aws [REDACTED:aws_access_key] ok`},
		{`line\nsk-abcdefghijklmnopqrstuvwx`, `line\n[REDACTED:api_key]`},
		{`"-----BEGIN RSA PRIVATE KEY-----\nMIIB\n-----END RSA PRIVATE KEY-----"`, `"[REDACTED:private_key]"`},
	}
	for _, tc := range cases {
		got, _ := redactRequestArchiveText(tc.in)
		require.Equal(t, tc.want, got, tc.in)
	}
	// Escaped JSON inside JSON (tool arguments) stays valid after redaction.
	doc := []byte(`{"arguments":"{\"password\":\"Sup3rSecretValue\",\"user\":\"bob\"}"}`)
	out, n := redactRequestArchiveJSON(doc)
	require.Equal(t, 1, n)
	require.True(t, json.Valid(out))
	require.NotContains(t, string(out), "Sup3rSecretValue")
}

func TestEncodeRequestArchiveLineEmbedsJSONBodyAndTurnMeta(t *testing.T) {
	turnMeta := `{\"turn_id\":\"turn-1\",\"session_id\":\"sess-1\",\"thread_source\":\"user\",\"turn_trigger\":\"composer\",\"request_kind\":\"turn\"}`
	body := []byte("{\n  \"model\": \"gpt-5\",\n  \"client_metadata\": {\"x-codex-turn-metadata\": \"" + turnMeta + "\"}\n}")
	rec := &RequestArchiveRecord{Version: 1, Transport: "http", Method: "POST", Path: "/v1/responses", body: body, BodyBytes: len(body)}
	rec.SetHeader(newTestArchiveHeader(), true)

	var line bytes.Buffer
	require.NoError(t, encodeRequestArchiveLine(rec, &line))
	require.Equal(t, 1, bytes.Count(line.Bytes(), []byte("\n")), "one record per line, pretty JSON is compacted")

	var got map[string]any
	require.NoError(t, json.Unmarshal(line.Bytes(), &got))
	require.Equal(t, "json", got["body_encoding"])
	require.Equal(t, "gpt-5", got["body"].(map[string]any)["model"])
	require.Equal(t, true, got["codex_client"])
	turn := got["turn"].(map[string]any)
	require.Equal(t, "turn-1", turn["turn_id"])
	require.Equal(t, "composer", turn["turn_trigger"])
	require.Equal(t, []any{requestArchiveRedacted}, got["headers"].(map[string]any)["Authorization"])
	require.EqualValues(t, 1, got["redactions"])
}

func TestEncodeRequestArchiveLineBinaryBodyIsBase64(t *testing.T) {
	body := []byte{0xff, 0x00, 0x10, 'P', 'N', 'G'}
	rec := &RequestArchiveRecord{Version: 1, Transport: "http", Method: "POST", Path: "/v1/images/edits", body: body, BodyBytes: len(body)}
	h := http.Header{}
	h.Set("Content-Type", "multipart/form-data; boundary=x")
	rec.SetHeader(h, true)
	var line bytes.Buffer
	require.NoError(t, encodeRequestArchiveLine(rec, &line))
	var got map[string]any
	require.NoError(t, json.Unmarshal(line.Bytes(), &got))
	require.Equal(t, "base64", got["body_encoding"])
	require.Equal(t, "/wAQUE5H", got["body_b64"])
	require.Equal(t, false, got["codex_client"])
}

func TestRequestArchiveServiceUploadsOneObjectPerBatch(t *testing.T) {
	store := newArchiveFakeStore()
	svc := newActiveArchiveService(t, store, nil)
	for i := 0; i < 3; i++ {
		rec := svc.Begin([]byte(`{"model":"gpt-5","input":"hi"}`))
		require.NotNil(t, rec)
		rec.Transport, rec.Method, rec.Path, rec.UserID = "http", "POST", "/v1/responses", 7
		rec.SetHeader(newTestArchiveHeader(), true)
		svc.Submit(rec)
	}
	svc.Stop()

	keys := store.keys()
	require.NotEmpty(t, keys)
	require.LessOrEqual(t, len(keys), requestArchiveEncoderCount, "each encoder flushes its own batch")
	var records []map[string]any
	for _, key := range keys {
		require.Regexp(t, `^request-archive/dt=\d{4}-\d{2}-\d{2}/hour=\d{2}/.+\.jsonl\.zst$`, key)
		records = append(records, decodeArchiveObject(t, store.objects[key])...)
	}
	require.Len(t, records, 3)
	require.EqualValues(t, 7, records[0]["user_id"])
	require.Zero(t, svc.budget.Load(), "every reservation is released after encoding")
	st := svc.Status()
	require.EqualValues(t, 3, st.UploadedRecords)
	require.EqualValues(t, len(keys), st.UploadedObjects)
}

func TestRequestArchiveServiceBudgetAndSizeCap(t *testing.T) {
	store := newArchiveFakeStore()
	svc := newActiveArchiveService(t, store, nil)

	svc.budget.Store(requestArchiveBudgetBytes - 2)
	require.Nil(t, svc.Begin([]byte("abc")), "over budget: not archived")
	require.EqualValues(t, 1, svc.Status().DroppedBudget)
	svc.budget.Store(0)

	big := svc.Begin(make([]byte, requestArchiveMaxBodyBytes+1))
	require.NotNil(t, big)
	require.Equal(t, "too_large", big.BodyOmitted)
	require.Nil(t, big.body)
	require.Zero(t, svc.budget.Load(), "an omitted body reserves nothing")
	svc.Discard(big)
}

func TestRequestArchiveDisabledCapturesNothing(t *testing.T) {
	svc := newArchiveServiceWithSettings(t, newArchiveFakeStore(), func(s *RequestArchiveSettings) { s.Enabled = false })
	require.False(t, svc.Active())
	require.Nil(t, svc.Begin([]byte(`{"model":"gpt-5"}`)))
	require.Equal(t, "disabled", svc.Status().Note)

	// Defaults reuse the backup S3 settings; without them the archive stays off.
	noBackup := NewRequestArchiveService(newArchiveMemSettingRepo(), nil, nil, nil)
	noBackup.Start()
	defer noBackup.Stop()
	require.False(t, noBackup.Active())
	require.NotEmpty(t, noBackup.Status().Note)
}

func TestRequestArchiveCleanupDeletesOnlyExpiredDayFolders(t *testing.T) {
	store := newArchiveFakeStore()
	now := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	svc := newActiveArchiveService(t, store, func(s *RequestArchiveSettings) { s.RetentionDays = 90 },
		func(s *RequestArchiveService) { s.now = func() time.Time { return now } })

	keep := []string{
		"request-archive/dt=2026-09-09/hour=00/a.jsonl.zst", // exactly 90 days ago: kept
		"request-archive/dt=2026-12-08/hour=09/b.jsonl.zst",
		"request-archive/notes/readme.txt",
		"backups/dt=2020-01-01/db.dump",
	}
	drop := []string{
		"request-archive/dt=2026-09-08/hour=23/c.jsonl.zst",
		"request-archive/dt=2026-01-01/hour=00/d.jsonl.zst",
	}
	for _, k := range append(append([]string{}, keep...), drop...) {
		store.objects[k] = []byte("x")
	}
	deleted, err := svc.CleanupExpired(context.Background())
	require.NoError(t, err)
	require.Equal(t, len(drop), deleted)
	require.ElementsMatch(t, keep, store.keys())
}

func TestRequestArchiveSettingsDefaultsAndNormalize(t *testing.T) {
	svc := NewRequestArchiveService(newArchiveMemSettingRepo(), nil, nil, nil)
	got, err := svc.GetSettings(context.Background())
	require.NoError(t, err)
	require.True(t, got.Enabled, "archiving is on by default")
	require.True(t, got.ReuseBackupS3)
	require.Equal(t, "request-archive/", got.Prefix)
	require.Equal(t, 90, got.RetentionDays)

	in := RequestArchiveSettings{Prefix: " /archive ", RetentionDays: -3}
	normalizeRequestArchiveSettings(&in)
	require.Equal(t, "archive/", in.Prefix)
	require.Zero(t, in.RetentionDays)
	require.Equal(t, "auto", in.Region)
}
