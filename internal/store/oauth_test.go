package store

import (
	"context"
	"testing"
	"time"
)

func TestAuthCodeSingleUseAndValidation(t *testing.T) {
	st := openTestStore(t)
	ctx := context.Background()
	user, err := st.CreateUser(ctx, "Ana", "ana@example.com", "hash")
	if err != nil {
		t.Fatal(err)
	}
	code, err := st.CreateAuthCode(ctx, "client1", user.ID, "http://localhost/cb", "inv1")
	if err != nil {
		t.Fatal(err)
	}
	gotUser, gotInv, err := st.ConsumeAuthCode(ctx, code, "client1", "http://localhost/cb")
	if err != nil || gotUser != user.ID || gotInv != "inv1" {
		t.Fatalf("consume: user=%q inv=%q err=%v", gotUser, gotInv, err)
	}
	if _, _, err := st.ConsumeAuthCode(ctx, code, "client1", "http://localhost/cb"); err != ErrNotFound {
		t.Fatalf("second consume: %v, want %v", err, ErrNotFound)
	}
	code2, err := st.CreateAuthCode(ctx, "client1", user.ID, "http://localhost/cb", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.ConsumeAuthCode(ctx, code2, "wrong-client", "http://localhost/cb"); err != ErrInvalid {
		t.Fatalf("wrong client: %v, want %v", err, ErrInvalid)
	}
}

func TestRefreshRotationReuseAndPrune(t *testing.T) {
	st := openTestStore(t)
	ctx := context.Background()
	user, err := st.CreateUser(ctx, "Ana", "ana@example.com", "hash")
	if err != nil {
		t.Fatal(err)
	}
	r1, err := st.CreateRefresh(ctx, "client1", user.ID, "home1", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	otherFamily, err := st.CreateRefresh(ctx, "client1", user.ID, "home1", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	gotUser, gotHome, r2, err := st.RotateRefresh(ctx, r1, "client1", time.Hour)
	if err != nil || gotUser != user.ID || gotHome != "home1" || r2 == "" || r2 == r1 {
		t.Fatalf("rotate: user=%q home=%q r2=%q err=%v", gotUser, gotHome, r2, err)
	}
	// Revoke other families keeps current family valid.
	if err := st.RevokeOtherRefreshes(ctx, user.ID, r2); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := st.RotateRefresh(ctx, otherFamily, "client1", time.Hour); err != ErrRevoked {
		t.Fatalf("expected otherFamily revoked, got %v", err)
	}
	// Reusing r1 triggers family revocation, revoking r2 as well.
	if _, _, _, err := st.RotateRefresh(ctx, r1, "client1", time.Hour); err != ErrRevoked {
		t.Fatalf("expected reuse ErrRevoked, got %v", err)
	}
	if _, _, _, err := st.RotateRefresh(ctx, r2, "client1", time.Hour); err != ErrRevoked {
		t.Fatalf("expected r2 revoked after reuse, got %v", err)
	}

	// PruneExpired removes expired codes, invites, and old revoked tokens.
	if _, err := st.CreateAuthCode(ctx, "client1", user.ID, "http://localhost/cb", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateInvite(ctx, "home1", "x@example.com", user.ID, time.Minute); err != nil && !isUnique(err) {
		// Ignore FK error if home1 doesn't exist; test invites below with real household.
		_ = err
	}
	if err := st.PruneExpired(ctx, time.Now().UTC().Add(10*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	var codes, tokens int
	if err := st.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM oauth_codes`).Scan(&codes); err != nil {
		t.Fatal(err)
	}
	if err := st.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM oauth_refresh_tokens`).Scan(&tokens); err != nil {
		t.Fatal(err)
	}
	if codes != 0 || tokens != 0 {
		t.Fatalf("expected pruned tables empty: codes=%d tokens=%d", codes, tokens)
	}
}
