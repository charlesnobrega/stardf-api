package store

import (
	"path/filepath"
	"testing"
	"time"
)

func newTestDB(t *testing.T) *DB {
	t.Helper()
	db, err := New(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.Migrate(); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	return db
}

func TestGetUnknownReturnsNil(t *testing.T) {
	db := newTestDB(t)
	sub, err := db.Get(999)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if sub != nil {
		t.Fatalf("expected nil for unknown id, got %+v", sub)
	}
}

func TestUpsertAndGet(t *testing.T) {
	db := newTestDB(t)
	want := Subscription{
		AniListID: 7742615,
		Plan:      "vip_monthly",
		Active:    true,
		ExpiresAt: time.Now().Add(30 * 24 * time.Hour).UTC().Truncate(time.Second),
		LivePixID: "sub_abc123",
	}
	if err := db.Upsert(want); err != nil {
		t.Fatalf("Upsert: %v", err)
	}

	got, err := db.Get(want.AniListID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got == nil {
		t.Fatal("expected subscription, got nil")
	}
	if !got.Active || got.Plan != want.Plan || got.LivePixID != want.LivePixID {
		t.Fatalf("mismatch: got %+v want %+v", got, want)
	}
}

func TestUpsertOverwritesExisting(t *testing.T) {
	db := newTestDB(t)
	base := Subscription{AniListID: 1, Plan: "vip_monthly", Active: true, ExpiresAt: time.Now().Add(time.Hour)}
	if err := db.Upsert(base); err != nil {
		t.Fatalf("Upsert: %v", err)
	}

	base.Active = false
	base.Plan = "vip_yearly"
	if err := db.Upsert(base); err != nil {
		t.Fatalf("Upsert update: %v", err)
	}

	got, err := db.Get(1)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.Active || got.Plan != "vip_yearly" {
		t.Fatalf("update not applied: %+v", got)
	}
}

func TestGetAutoExpiresPastSubscription(t *testing.T) {
	db := newTestDB(t)
	sub := Subscription{
		AniListID: 2,
		Plan:      "vip_monthly",
		Active:    true,
		ExpiresAt: time.Now().Add(-time.Hour), // already expired
	}
	if err := db.Upsert(sub); err != nil {
		t.Fatalf("Upsert: %v", err)
	}

	got, err := db.Get(2)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.Active {
		t.Fatal("expired subscription should be reported inactive")
	}

	// The expiry must also be persisted, not just returned.
	again, err := db.Get(2)
	if err != nil {
		t.Fatalf("Get again: %v", err)
	}
	if again.Active {
		t.Fatal("expiry was not persisted")
	}
}
