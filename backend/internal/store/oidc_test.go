package store

import (
	"bytes"
	"context"
	"path/filepath"
	"testing"
)

func openOIDCTestStore(t *testing.T) *Store {
	t.Helper()
	st, err := Open(filepath.Join(t.TempDir(), "data"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func TestOIDCSettingsEncryptSecretAndRoundTrip(t *testing.T) {
	st := openOIDCTestStore(t)
	ctx := context.Background()
	defaults, err := st.GetOIDCSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if defaults.Enabled || defaults.ProviderName != "SSO" || defaults.Scopes != "openid profile email groups" {
		t.Fatalf("unexpected defaults: %+v", defaults)
	}
	want := &OIDCSettings{
		Enabled: true, ProviderName: "Pocket ID", IssuerURL: "https://auth.example.test",
		ClientID: "buzz", ClientSecret: "super-secret-value", Scopes: "openid profile email groups",
		AllowedEmails: []string{"owner@example.test"}, AllowedGroups: []string{"admins"},
	}
	if err := st.SaveOIDCSettings(ctx, want); err != nil {
		t.Fatal(err)
	}
	var blob []byte
	if err := st.db.QueryRow(`SELECT client_secret_blob FROM oidc_settings WHERE id=1`).Scan(&blob); err != nil {
		t.Fatal(err)
	}
	if len(blob) == 0 || bytes.Contains(blob, []byte("super-secret-value")) {
		t.Fatal("client secret was stored without encryption")
	}
	got, err := st.GetOIDCSettings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Enabled || got.ClientSecret != want.ClientSecret || got.ProviderName != want.ProviderName ||
		len(got.AllowedEmails) != 1 || got.AllowedEmails[0] != "owner@example.test" ||
		len(got.AllowedGroups) != 1 || got.AllowedGroups[0] != "admins" {
		t.Fatalf("settings round trip mismatch: %+v", got)
	}
}

func TestOIDCLinkEncryptionReplaceConflictAndDelete(t *testing.T) {
	st := openOIDCTestStore(t)
	ctx := context.Background()
	first := &OIDCLink{
		Issuer: "https://auth.example.test", Subject: "sub-1", ServerID: "srv-1",
		UserID: "user-1", UserName: "Owner", Email: "owner@example.test",
		LinkDeviceID: "music-link-1", LinkToken: "link-token-1",
	}
	if replaced, err := st.SaveOIDCLink(ctx, first); err != nil || replaced != nil {
		t.Fatalf("first save: replaced=%v err=%v", replaced, err)
	}
	var blob []byte
	if err := st.db.QueryRow(`SELECT link_token_blob FROM oidc_links WHERE subject='sub-1'`).Scan(&blob); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(blob, []byte("link-token-1")) {
		t.Fatal("link credential was stored without encryption")
	}
	got, err := st.GetOIDCLink(ctx, first.Issuer, first.Subject)
	if err != nil || got.LinkToken != first.LinkToken || got.UserID != first.UserID {
		t.Fatalf("get link: %+v err=%v", got, err)
	}
	if _, err := st.GetOIDCLinkForUser(ctx, first.Issuer, first.ServerID, first.UserID); err != nil {
		t.Fatal(err)
	}

	// Same subject bound to a different account is refused.
	conflict := *first
	conflict.UserID = "user-2"
	conflict.UserName = "Other"
	if _, err := st.SaveOIDCLink(ctx, &conflict); err != ErrOIDCLinkConflict {
		t.Fatalf("conflicting subject save err = %v, want ErrOIDCLinkConflict", err)
	}

	// Re-linking the same account with a new subject replaces and returns old.
	second := *first
	second.Subject = "sub-2"
	second.LinkToken = "link-token-2"
	second.LinkDeviceID = "music-link-2"
	replaced, err := st.SaveOIDCLink(ctx, &second)
	if err != nil {
		t.Fatal(err)
	}
	if replaced == nil || replaced.Subject != "sub-1" || replaced.LinkToken != "link-token-1" {
		t.Fatalf("replaced link = %+v", replaced)
	}
	if _, err := st.GetOIDCLink(ctx, first.Issuer, "sub-1"); err != ErrNotFound {
		t.Fatalf("old subject still resolves: %v", err)
	}

	// Same subject re-link also returns the previous credential for revocation.
	third := second
	third.LinkToken = "link-token-3"
	replaced, err = st.SaveOIDCLink(ctx, &third)
	if err != nil || replaced == nil || replaced.LinkToken != "link-token-2" {
		t.Fatalf("same-subject replace = %+v err=%v", replaced, err)
	}

	deleted, err := st.DeleteOIDCLinkForUser(ctx, third.Issuer, third.ServerID, third.UserID)
	if err != nil || deleted == nil || deleted.LinkToken != third.LinkToken {
		t.Fatalf("delete by user = %+v err=%v", deleted, err)
	}
	if _, err := st.GetOIDCLink(ctx, third.Issuer, third.Subject); err != ErrNotFound {
		t.Fatalf("deleted link still resolves: %v", err)
	}

	// Delete across issuers for unlink.
	for _, issuer := range []string{"https://a.example.test", "https://b.example.test"} {
		link := *first
		link.Issuer = issuer
		link.Subject = "subject-" + issuer
		link.UserID = "user-3"
		link.ServerID = "srv-3"
		if _, err := st.SaveOIDCLink(ctx, &link); err != nil {
			t.Fatal(err)
		}
	}
	removed, err := st.DeleteOIDCLinksForUser(ctx, "srv-3", "user-3")
	if err != nil || len(removed) != 2 {
		t.Fatalf("delete across issuers = %d err=%v", len(removed), err)
	}
}

func TestOIDCFlowSealRoundTripAndTamper(t *testing.T) {
	st := openOIDCTestStore(t)
	payload := []byte(`{"mode":"login","state":"state-secret"}`)
	sealed, err := st.SealOIDCFlow(payload)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains([]byte(sealed), []byte("state-secret")) {
		t.Fatal("flow cookie payload was not encrypted")
	}
	opened, err := st.OpenOIDCFlow(sealed)
	if err != nil || !bytes.Equal(opened, payload) {
		t.Fatalf("flow round trip: %q err=%v", opened, err)
	}
	if _, err := st.OpenOIDCFlow(sealed + "x"); err == nil {
		t.Fatal("tampered flow cookie was accepted")
	}
	if _, err := st.OpenOIDCFlow(""); err == nil {
		t.Fatal("empty flow cookie was accepted")
	}
}
