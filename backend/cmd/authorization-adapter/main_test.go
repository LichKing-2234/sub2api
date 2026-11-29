package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestProtocol(t *testing.T) {
	const good = "local-service-credential"
	const other = "another-service-credential"
	const one = `{"schemaVersion":1,"subjectId":"one"}`
	const second = `{"schemaVersion":1,"subjectId":"two"}`
	const unknown = `{"schemaVersion":1,"subjectId":"unknown"}`
	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	digest := sha256.Sum256([]byte(good))
	cfg := config{"supplier-instance", hex.EncodeToString(digest[:]), map[string]int64{"one": 8, "two": 12}, nil, []int64{9}, nil}
	hash, err := cfg.validate()
	if err != nil {
		t.Fatal(err)
	}
	handler := &adapter{db, cfg, hash}

	call := func(method, path, token, body string, status int, want string) {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		out := httptest.NewRecorder()
		handler.ServeHTTP(out, req)
		if out.Code != status || out.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("got HTTP %d for %s, expected %d", out.Code, path, status)
		}
		if want == "" {
			if out.Body.Len() != 0 {
				t.Fatal("unexpected error details")
			}
			return
		}
		var result json.RawMessage
		if err := json.Unmarshal(out.Body.Bytes(), &result); err != nil || string(result) != want {
			t.Fatalf("unexpected protocol response: %s", out.Body.String())
		}
	}
	mock.ExpectQuery(candidateQuery).WithArgs(0, "{9}").WillReturnRows(sqlmock.NewRows([]string{"id"}))
	call(http.MethodGet, manifestPath, good, "", 200, `{"schemaVersion":1,"instanceId":"supplier-instance","capabilities":["model-authorization"]}`)
	call(http.MethodGet, manifestPath, other, "", 403, "")
	call(http.MethodPost, discoveryPath, other, one, 403, "")
	call(http.MethodPost, discoveryPath, good, unknown, 403, "")
	call(http.MethodPost, discoveryPath, good, `{"schemaVersion":1,"subjectId":"one","account":12}`, 400, "")
	call(http.MethodPost, discoveryPath, good, one+one, 400, "")
	call(http.MethodPost, "/v1/responses", good, one, 404, "")
	mock.ExpectQuery(candidateQuery).WithArgs(8, "{9}").WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(2).AddRow(98))
	call(http.MethodPost, discoveryPath, good, one, 200, `{"schemaVersion":1,"instanceId":"supplier-instance","subjectId":"one","items":[{"ref":"2","displayName":"Relay 授权 #2"},{"ref":"98","displayName":"Relay 授权 #98"}]}`)
	mock.ExpectQuery(candidateQuery).WithArgs(12, "{9}").WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(nil))
	call(http.MethodPost, discoveryPath, good, second, 200, `{"schemaVersion":1,"instanceId":"supplier-instance","subjectId":"two","items":[]}`)
	mock.ExpectQuery(candidateQuery).WithArgs(12, "{9}").WillReturnRows(sqlmock.NewRows([]string{"id"}))
	call(http.MethodPost, discoveryPath, good, second, 403, "")
	mock.ExpectQuery(candidateQuery).WithArgs(8, "{9}").WillReturnError(errors.New("private database details"))
	call(http.MethodPost, discoveryPath, good, one, 503, "")
	rows := sqlmock.NewRows([]string{"id"})
	for i := 1; i <= 257; i++ {
		rows.AddRow(i)
	}
	mock.ExpectQuery(candidateQuery).WithArgs(8, "{9}").WillReturnRows(rows)
	call(http.MethodPost, discoveryPath, good, one, 503, "")
	call(http.MethodPost, versionedDiscoveryPath, good, `{"schemaVersion":2,"subjectId":"one"}`, 404, "")
	handler.cfg.AuthorizationVersions = map[string]string{"98": "issuer-revision-1", "120": "unrelated"}
	mock.ExpectQuery(candidateQuery).WithArgs(8, "{9}").WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(2).AddRow(98))
	call(http.MethodPost, versionedDiscoveryPath, good, `{"schemaVersion":2,"subjectId":"one"}`, 200, `{"schemaVersion":2,"instanceId":"supplier-instance","subjectId":"one","items":[{"ref":"98","displayName":"Relay 授权 #98","version":"issuer-revision-1"}]}`)
	const agent = `{"schemaVersion":3,"purpose":"agent-default","subjectId":"one"}`
	call(http.MethodPost, typedDiscoveryPath, good, agent, 404, "")
	handler.cfg.AgentAccounts = map[string]int64{"one": 19}
	call(http.MethodPost, typedDiscoveryPath, good, `{"schemaVersion":3,"purpose":"agent-default","subjectId":"two"}`, 403, "")
	call(http.MethodPost, typedDiscoveryPath, good, `{"schemaVersion":3,"subjectId":"one"}`, 400, "")
	call(http.MethodPost, versionedDiscoveryPath, good, `{"schemaVersion":2,"purpose":"agent-default","subjectId":"one"}`, 400, "")
	mock.ExpectQuery(candidateQuery).WithArgs(19, "{9}").WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(120))
	call(http.MethodPost, typedDiscoveryPath, good, agent, 200, `{"schemaVersion":3,"instanceId":"supplier-instance","subjectId":"one","purpose":"agent-default","items":[{"ref":"120","displayName":"Relay 授权 #120","version":"unrelated"}]}`)
	mock.ExpectQuery(candidateQuery).WithArgs(8, "{9}").WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(98))
	call(http.MethodPost, typedDiscoveryPath, good, `{"schemaVersion":3,"purpose":"personal","subjectId":"one"}`, 200, `{"schemaVersion":3,"instanceId":"supplier-instance","subjectId":"one","purpose":"personal","items":[{"ref":"98","displayName":"Relay 授权 #98","version":"issuer-revision-1"}]}`)
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestRejectsIncompleteOrUnsafeConfig(t *testing.T) {
	valid := config{"supplier-instance", strings.Repeat("01", 32), map[string]int64{"verified": 123}, nil, []int64{9}, nil}
	for _, change := range []func(*config){
		func(c *config) { c.InstanceID = "Bad ID" },
		func(c *config) { c.ServiceTokenSHA256 = "bad" },
		func(c *config) { c.EligibleGroupIDs = nil },
		func(c *config) { c.EligibleGroupIDs = []int64{0} },
		func(c *config) { c.Accounts = nil },
		func(c *config) { c.AgentAccounts = map[string]int64{"one": 0} },
		func(c *config) { c.AuthorizationVersions = map[string]string{"01": "issuer-v1"} },
		func(c *config) { c.AuthorizationVersions = map[string]string{"1": "  "} },
		func(c *config) { c.Accounts = map[string]int64{"verified": 0} },
	} {
		cfg := valid
		change(&cfg)
		if _, err := cfg.validate(); err == nil {
			t.Fatal("invalid configuration accepted")
		}
	}
}
