package main

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"log"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/lib/pq"
)

const manifestPath = "/.well-known/agent-infra-adapter"
const discoveryPath = "/v1/model-authorizations"
const versionedDiscoveryPath = "/v2/model-authorizations"
const typedDiscoveryPath = "/v3/model-authorizations"

type config struct {
	InstanceID         string           `json:"instanceId"`
	ServiceTokenSHA256 string           `json:"serviceTokenSha256"`
	Accounts           map[string]int64 `json:"accounts"`
	AgentAccounts      map[string]int64 `json:"agentAccounts,omitempty"`
	EligibleGroupIDs   []int64          `json:"eligibleGroupIds"`
	// Issuer-provided, immutable version per Sub2API Key ID. Contains no credentials.
	AuthorizationVersions map[string]string `json:"authorizationVersions,omitempty"`
}

var instanceIDPattern = regexp.MustCompile(`^[a-z][a-z0-9-]{0,62}$`)

func (c config) validate() ([]byte, error) {
	digest, err := hex.DecodeString(c.ServiceTokenSHA256)
	if err != nil || len(digest) != sha256.Size || !instanceIDPattern.MatchString(c.InstanceID) ||
		len(c.EligibleGroupIDs) == 0 || c.Accounts == nil {
		return nil, errors.New("invalid adapter configuration")
	}
	for _, group := range c.EligibleGroupIDs {
		if group < 1 {
			return nil, errors.New("invalid eligible group")
		}
	}
	for _, mappings := range []map[string]int64{c.Accounts, c.AgentAccounts} {
		for subject, account := range mappings {
			if subject == "" || utf8.RuneCountInString(subject) > 256 || account < 1 {
				return nil, errors.New("invalid subject mapping")
			}
		}
	}
	for ref, version := range c.AuthorizationVersions {
		id, err := strconv.ParseInt(ref, 10, 64)
		if err != nil || id < 1 || strconv.FormatInt(id, 10) != ref || strings.TrimSpace(version) == "" || len(version) > 256 {
			return nil, errors.New("invalid authorization version")
		}
	}
	return digest, nil
}

// The outer join distinguishes a disabled or deleted user from an active user
// with no usable keys. Both decisions use the same database snapshot.
const candidateQuery = `
SELECT candidate.id
FROM public.users u
LEFT JOIN LATERAL (
	SELECT k.id
	FROM public.api_keys k
	JOIN public.groups g ON g.id = k.group_id
	WHERE k.user_id = u.id AND k.deleted_at IS NULL AND k.status = 'active'
	  AND g.deleted_at IS NULL AND g.status = 'active' AND g.id = ANY($2::bigint[])
	  AND CASE WHEN g.subscription_type = 'subscription' THEN EXISTS (
	      SELECT 1 FROM public.user_subscriptions s
	      WHERE s.user_id = u.id AND s.group_id = g.id AND s.deleted_at IS NULL
	        AND s.status = 'active' AND s.expires_at > CURRENT_TIMESTAMP
	  ) ELSE (
	      (NOT g.is_exclusive AND NOT u.restrict_public_groups)
	      OR EXISTS (
	          SELECT 1 FROM public.user_allowed_groups allowed
	          WHERE allowed.user_id = u.id AND allowed.group_id = g.id
	      )
	  ) END
	  AND (k.expires_at IS NULL OR k.expires_at > CURRENT_TIMESTAMP)
	  AND (k.quota = 0 OR k.quota_used < k.quota)
	ORDER BY k.id
	LIMIT 257
) candidate ON true
WHERE u.id = $1 AND u.deleted_at IS NULL AND u.status = 'active'
ORDER BY candidate.id`

type item struct {
	Ref         string `json:"ref"`
	DisplayName string `json:"displayName"`
	Version     string `json:"version,omitempty"`
}

type adapter struct {
	db     *sql.DB
	cfg    config
	digest []byte
}

func (a *adapter) candidates(ctx context.Context, account int64) ([]item, error) {
	rows, err := a.db.QueryContext(ctx, candidateQuery, account, pq.Array(a.cfg.EligibleGroupIDs))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var items []item
	for rows.Next() {
		if items == nil {
			items = make([]item, 0)
		}
		var id sql.NullInt64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		if id.Valid {
			if len(items) == 256 || id.Int64 < 1 {
				return nil, errors.New("candidate range is incompatible")
			}
			ref := strconv.FormatInt(id.Int64, 10)
			items = append(items, item{Ref: ref, DisplayName: "Relay 授权 #" + ref})
		}
	}
	return items, rows.Err()
}

func decode(r io.Reader, target any) error {
	d := json.NewDecoder(r)
	d.DisallowUnknownFields()
	if err := d.Decode(target); err != nil {
		return err
	}
	var trailing any
	if err := d.Decode(&trailing); err != io.EOF {
		return errors.New("invalid trailing JSON")
	}
	return nil
}

func (a *adapter) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	manifest := r.Method == http.MethodGet && r.URL.Path == manifestPath
	typed := r.URL.Path == typedDiscoveryPath && a.cfg.AgentAccounts != nil
	versioned := r.Method == http.MethodPost && (r.URL.Path == versionedDiscoveryPath || typed) && a.cfg.AuthorizationVersions != nil
	discover := r.Method == http.MethodPost && (r.URL.Path == discoveryPath || versioned)
	if !manifest && !discover {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	got := sha256.Sum256([]byte(token))
	if !ok || len(token) < 16 || len(token) > 8192 || subtle.ConstantTimeCompare(got[:], a.digest) != 1 {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
	defer cancel()
	if manifest {
		// Account IDs in the mapping must be positive. This checks database
		// connectivity and column privileges without looking up a real subject.
		if _, err := a.candidates(ctx, 0); err != nil {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(struct {
			SchemaVersion int      `json:"schemaVersion"`
			InstanceID    string   `json:"instanceId"`
			Capabilities  []string `json:"capabilities"`
		}{1, a.cfg.InstanceID, []string{"model-authorization"}})
		return
	}
	var query struct {
		Purpose       *string `json:"purpose"`
		SchemaVersion int     `json:"schemaVersion"`
		SubjectID     string  `json:"subjectId"`
	}
	expectedVersion := 1
	if typed {
		expectedVersion = 3
	} else if versioned {
		expectedVersion = 2
	}
	if err := decode(http.MaxBytesReader(w, r.Body, 4096), &query); err != nil ||
		query.SchemaVersion != expectedVersion || query.SubjectID == "" || utf8.RuneCountInString(query.SubjectID) > 256 {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	mappings := a.cfg.Accounts
	if typed {
		if query.Purpose == nil || (*query.Purpose != "personal" && *query.Purpose != "agent-default") {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if *query.Purpose == "agent-default" {
			mappings = a.cfg.AgentAccounts
		}
	} else if query.Purpose != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	account, ok := mappings[query.SubjectID]
	if !ok {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	items, err := a.candidates(ctx, account)
	if err != nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	if items == nil {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	if versioned {
		available := make([]item, 0, len(items))
		for _, candidate := range items {
			if version, ok := a.cfg.AuthorizationVersions[candidate.Ref]; ok {
				candidate.Version = version
				available = append(available, candidate)
			}
		}
		items = available
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(struct {
		SchemaVersion int     `json:"schemaVersion"`
		InstanceID    string  `json:"instanceId"`
		SubjectID     string  `json:"subjectId"`
		Purpose       *string `json:"purpose,omitempty"`
		Items         []item  `json:"items"`
	}{expectedVersion, a.cfg.InstanceID, query.SubjectID, query.Purpose, items})
}

func run() error {
	configPath := flag.String("config", "", "path to the operator's instance and subject configuration")
	dsnPath := flag.String("database-url-file", "", "path to the read-only Sub2API database connection string")
	listen := flag.String("listen", "127.0.0.1:8090", "HTTP listener behind the provider's HTTPS endpoint")
	flag.Parse()
	if *configPath == "" || *dsnPath == "" {
		return errors.New("both -config and -database-url-file are required")
	}
	f, err := os.Open(*configPath)
	if err != nil {
		return errors.New("cannot open adapter configuration")
	}
	defer f.Close()
	var cfg config
	if err := decode(f, &cfg); err != nil {
		return errors.New("invalid adapter configuration")
	}
	digest, err := cfg.validate()
	if err != nil {
		return err
	}
	dsn, err := os.ReadFile(*dsnPath)
	if err != nil || strings.TrimSpace(string(dsn)) == "" {
		return errors.New("cannot read database connection configuration")
	}
	db, err := sql.Open("postgres", strings.TrimSpace(string(dsn)))
	if err != nil {
		return errors.New("invalid database connection configuration")
	}
	defer db.Close()
	db.SetMaxOpenConns(8)
	db.SetMaxIdleConns(2)
	server := &http.Server{Addr: *listen, Handler: &adapter{db, cfg, digest},
		ReadHeaderTimeout: 3 * time.Second, ReadTimeout: 5 * time.Second,
		WriteTimeout: 5 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 16384}
	return server.ListenAndServe()
}

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}
