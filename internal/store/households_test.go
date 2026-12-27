package store

import (
	"context"
	"testing"
	"time"
)

func TestRemoveParticipantPayerOutsideSplit(t *testing.T) {
	st := openTestStore(t)
	ctx := context.Background()
	ana, home, anaPart := testHousehold(t, st)
	payer := testParticipant(t, st, home, "Payer")
	unused := testParticipant(t, st, home, "Unused")
	util := testUtility(t, st, home)

	// Unused participant with zero references is hard-deleted.
	if err := st.RemoveParticipant(ctx, home, unused); err != nil {
		t.Fatal(err)
	}
	var unusedCount int
	if err := st.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM participants WHERE id = ?`, unused).Scan(&unusedCount); err != nil {
		t.Fatal(err)
	}
	if unusedCount != 0 {
		t.Fatalf("expected unused participant hard-deleted, count=%d", unusedCount)
	}

	// Open bill where payer is outside the split blocks removal.
	billID, err := st.CreateBill(ctx, NewBill{
		HouseholdID:         home,
		UtilityID:           util,
		PeriodStart:         date(2026, 1, 1),
		PeriodEnd:           date(2026, 1, 31),
		DueDate:             date(2026, 2, 10),
		AmountCents:         5000,
		PaidByParticipantID: payer,
		SplitMethod:         "equal",
		CreatedBy:           ana,
		Shares:              []NewShare{{ParticipantID: anaPart, AmountCents: 5000}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.RemoveParticipant(ctx, home, payer); err != ErrOpenBills {
		t.Fatalf("expected ErrOpenBills for payer outside split, got %v", err)
	}

	// Once settled, payer is soft-deactivated (not hard-deleted, no FK error).
	if err := st.SetSharePaid(ctx, home, billID, anaPart, true); err != nil {
		t.Fatal(err)
	}
	if err := st.RemoveParticipant(ctx, home, payer); err != nil {
		t.Fatalf("expected soft-deactivate to succeed on settled bill, got %v", err)
	}
	var active int
	if err := st.db.QueryRowContext(ctx, `SELECT active FROM participants WHERE id = ?`, payer).Scan(&active); err != nil {
		t.Fatal(err)
	}
	if active != 0 {
		t.Fatalf("expected payer deactivated, active=%d", active)
	}
}

func TestAcceptInviteErrorsAndLinking(t *testing.T) {
	st := openTestStore(t)
	ctx := context.Background()
	ana, home, _ := testHousehold(t, st)
	existing, err := st.AddParticipant(ctx, home, "Luis Old", "luis@example.com")
	if err != nil {
		t.Fatal(err)
	}
	luis, err := st.CreateUser(ctx, "Luis", "luis@example.com", "hash")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := st.CreateInvite(ctx, home, "luis@example.com", ana, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AcceptInvite(ctx, raw, "other", "other@example.com"); err != ErrEmailMismatch {
		t.Fatalf("expected ErrEmailMismatch, got %v", err)
	}
	gotHome, err := st.AcceptInvite(ctx, raw, luis.ID, luis.Email)
	if err != nil || gotHome != home {
		t.Fatalf("accept invite: home=%q err=%v", gotHome, err)
	}
	pid, err := st.ParticipantForUser(ctx, home, luis.ID)
	if err != nil || pid != existing {
		t.Fatalf("expected linked existing participant %q, got %q (err=%v)", existing, pid, err)
	}
	if _, err := st.AcceptInvite(ctx, raw, luis.ID, luis.Email); err != ErrUsed {
		t.Fatalf("expected ErrUsed on replay, got %v", err)
	}
	expRaw, err := st.CreateInvite(ctx, home, "exp@example.com", ana, -time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AcceptInvite(ctx, expRaw, "u2", "exp@example.com"); err != ErrExpired {
		t.Fatalf("expected ErrExpired, got %v", err)
	}
}
