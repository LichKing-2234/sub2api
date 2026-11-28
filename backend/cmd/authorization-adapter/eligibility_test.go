package main

import (
	"database/sql"
	"fmt"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/lib/pq"
)

// Run against a disposable migrated supplier database. All fixture rows and
// permission changes live in one transaction that is rolled back.
func TestPostgresPersistentEntitlements(t *testing.T) {
	dsn := os.Getenv("SUB2API_ADAPTER_TEST_DSN")
	if dsn == "" {
		t.Skip("set SUB2API_ADAPTER_TEST_DSN to a disposable migrated database")
	}
	db, err := sql.Open("postgres", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()

	rowID := func(query string, args ...any) int64 {
		t.Helper()
		var id int64
		if err := tx.QueryRow(query, args...).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	mutate := func(query string, args ...any) {
		t.Helper()
		if _, err := tx.Exec(query, args...); err != nil {
			t.Fatal(err)
		}
	}
	prefix := fmt.Sprintf("adapter-eligibility-%d", time.Now().UnixNano())
	user := rowID("INSERT INTO public.users(email,password_hash) VALUES ($1,'fixture') RETURNING id", prefix+"@fixture.invalid")
	other := rowID("INSERT INTO public.users(email,password_hash) VALUES ($1,'fixture') RETURNING id", prefix+"-other@fixture.invalid")
	group := func(kind string, exclusive bool) int64 {
		return rowID("INSERT INTO public.groups(name,subscription_type,is_exclusive) VALUES ($1,$2,$3) RETURNING id", fmt.Sprintf("%s-%s-%t", prefix, kind, exclusive), kind, exclusive)
	}
	public := group("standard", false)
	exclusive := group("standard", true)
	subscription := group("subscription", true)
	key := func(group int64) int64 {
		return rowID("INSERT INTO public.api_keys(user_id,group_id,key,name) VALUES ($1,$2,$3,'fixture') RETURNING id", user, group, fmt.Sprintf("%s-%d", prefix, group))
	}
	publicKey, exclusiveKey, subscribedKey := key(public), key(exclusive), key(subscription)
	groups := pq.Array([]int64{public, exclusive, subscription})
	assertRefs := func(stage string, want ...int64) {
		t.Helper()
		rows, err := tx.Query(candidateQuery, user, groups)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var got []int64
		for rows.Next() {
			var id sql.NullInt64
			if err := rows.Scan(&id); err != nil {
				t.Fatal(err)
			}
			if id.Valid {
				got = append(got, id.Int64)
			}
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(got, want) {
			t.Fatalf("%s: got refs %v, want %v", stage, got, want)
		}
	}
	mutate("INSERT INTO public.user_allowed_groups(user_id,group_id) VALUES ($1,$2),($3,$2),($1,$4)", user, exclusive, other, subscription)
	mutate("INSERT INTO public.user_subscriptions(user_id,group_id,starts_at,expires_at,status) VALUES ($1,$2,now(),now()+interval '1 day','active'),($3,$2,now(),now()+interval '1 day','active')", user, subscription, other)
	assertRefs("unrestricted public, explicitly allowed exclusive and active subscription", publicKey, exclusiveKey, subscribedKey)
	mutate("DELETE FROM public.user_allowed_groups WHERE user_id=$1 AND group_id=$2", user, exclusive)
	assertRefs("exclusive permission revoked for original user", publicKey, subscribedKey)
	mutate("UPDATE public.users SET restrict_public_groups=true WHERE id=$1", user)
	assertRefs("public group restricted for this user", subscribedKey)
	mutate("INSERT INTO public.user_allowed_groups(user_id,group_id) VALUES ($1,$2)", user, public)
	assertRefs("restricted public group explicitly allowed", publicKey, subscribedKey)
	mutate("DELETE FROM public.user_allowed_groups WHERE user_id=$1 AND group_id=$2", user, public)
	assertRefs("public grant removed for restricted user", subscribedKey)
	mutate("UPDATE public.user_subscriptions SET expires_at=now()-interval '1 second' WHERE user_id=$1 AND group_id=$2", user, subscription)
	assertRefs("expired subscription despite active Key and user_allowed_groups grant")
	mutate("UPDATE public.user_subscriptions SET expires_at=now()+interval '1 day',status='suspended' WHERE user_id=$1 AND group_id=$2", user, subscription)
	assertRefs("suspended subscription")
	mutate("UPDATE public.user_subscriptions SET status='active',deleted_at=now() WHERE user_id=$1 AND group_id=$2", user, subscription)
	assertRefs("soft-deleted subscription")
	mutate("DELETE FROM public.user_subscriptions WHERE user_id=$1 AND group_id=$2", user, subscription)
	assertRefs("subscription removed while other user's subscription remains active")
	mutate("UPDATE public.users SET restrict_public_groups=false WHERE id=$1", user)
	assertRefs("default public access restored", publicKey)
	var active int
	if err := tx.QueryRow("SELECT count(*) FROM public.api_keys WHERE user_id=$1 AND status='active'", user).Scan(&active); err != nil || active != 3 {
		t.Fatalf("active fixture keys after entitlement changes: count=%d err=%v", active, err)
	}
}
