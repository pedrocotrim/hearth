package store

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"hearth/internal/billing"
)

const billSelect = `
SELECT
    b.id, b.household_id, b.utility_id, u.name, u.provider, u.category,
    b.period_start, b.period_end, b.due_date, b.amount_cents,
    b.paid_by_participant_id, COALESCE(payer.name, ''),
    b.invoice_ref, b.notes, b.split_method, b.created_by, b.created_at, b.cancelled_at
FROM bills b
JOIN utilities u ON u.id = b.utility_id
LEFT JOIN participants payer ON payer.id = b.paid_by_participant_id`

func (s *Store) CreateUtility(ctx context.Context, householdID, name, provider, category string) (Utility, error) {
	id, err := newID()
	if err != nil {
		return Utility{}, err
	}
	now := time.Now().UTC()
	_, err = s.db.ExecContext(ctx, `INSERT INTO utilities (id, household_id, name, provider, category, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		id, householdID, name, provider, category, fmtTS(now))
	if err != nil {
		return Utility{}, err
	}
	return Utility{ID: id, HouseholdID: householdID, Name: name, Provider: provider, Category: category, CreatedAt: now}, nil
}

func (s *Store) UpdateUtility(ctx context.Context, householdID, utilityID, name, provider, category string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE utilities SET name = ?, provider = ?, category = ? WHERE id = ? AND household_id = ?`,
		name, provider, category, utilityID, householdID)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) Utilities(ctx context.Context, householdID string) ([]Utility, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, household_id, name, provider, category, repeats, created_at FROM utilities WHERE household_id = ? ORDER BY name COLLATE NOCASE`, householdID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Utility
	for rows.Next() {
		var u Utility
		var created string
		var repeats int
		if err := rows.Scan(&u.ID, &u.HouseholdID, &u.Name, &u.Provider, &u.Category, &repeats, &created); err != nil {
			return nil, err
		}
		u.Repeats = repeats == 1
		u.CreatedAt, err = parseTS(created)
		if err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

func (s *Store) SetExemptions(ctx context.Context, householdID, utilityID string, participantIDs []string) error {
	return s.withTx(ctx, func(tx *sql.Tx) error {
		var owner string
		err := tx.QueryRowContext(ctx, `SELECT household_id FROM utilities WHERE id = ?`, utilityID).Scan(&owner)
		if errors.Is(err, sql.ErrNoRows) || (err == nil && owner != householdID) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM utility_exemptions WHERE utility_id = ?`, utilityID); err != nil {
			return err
		}
		for _, id := range participantIDs {
			var n int
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM participants WHERE id = ? AND household_id = ? AND active = 1`, id, householdID).Scan(&n); err != nil {
				return err
			}
			if n != 1 {
				return ErrInvalid
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO utility_exemptions (utility_id, participant_id) VALUES (?, ?)`, utilityID, id); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *Store) ExemptionSet(ctx context.Context, householdID, utilityID string) (map[string]struct{}, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT e.participant_id
		FROM utility_exemptions e
		JOIN utilities u ON u.id = e.utility_id
		WHERE e.utility_id = ? AND u.household_id = ?`, utilityID, householdID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]struct{}{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = struct{}{}
	}
	return out, rows.Err()
}

func (s *Store) AllExemptionSets(ctx context.Context, householdID string) (map[string]map[string]struct{}, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT e.utility_id, e.participant_id
		FROM utility_exemptions e
		JOIN utilities u ON u.id = e.utility_id
		WHERE u.household_id = ?`, householdID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]map[string]struct{}{}
	for rows.Next() {
		var utilityID, participantID string
		if err := rows.Scan(&utilityID, &participantID); err != nil {
			return nil, err
		}
		if out[utilityID] == nil {
			out[utilityID] = map[string]struct{}{}
		}
		out[utilityID][participantID] = struct{}{}
	}
	return out, rows.Err()
}

func (s *Store) CreateBill(ctx context.Context, in NewBill) (string, error) {
	if err := validateShares(in); err != nil {
		return "", err
	}
	id, err := newID()
	if err != nil {
		return "", err
	}
	now := time.Now().UTC()
	err = s.withTx(ctx, func(tx *sql.Tx) error {
		var owner string
		err := tx.QueryRowContext(ctx, `SELECT household_id FROM utilities WHERE id = ?`, in.UtilityID).Scan(&owner)
		if errors.Is(err, sql.ErrNoRows) || (err == nil && owner != in.HouseholdID) {
			return ErrInvalid
		}
		if err != nil {
			return err
		}
		for _, sh := range in.Shares {
			ok, err := activeParticipant(ctx, tx, in.HouseholdID, sh.ParticipantID)
			if err != nil {
				return err
			}
			if !ok {
				return ErrInvalid
			}
		}
		if in.PaidByParticipantID != "" {
			ok, err := activeParticipant(ctx, tx, in.HouseholdID, in.PaidByParticipantID)
			if err != nil {
				return err
			}
			if !ok {
				return ErrInvalid
			}
		}
		var payer any
		if in.PaidByParticipantID != "" {
			payer = in.PaidByParticipantID
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO bills (
			id, household_id, utility_id, period_start, period_end, due_date, amount_cents,
			paid_by_participant_id, invoice_ref, notes, split_method, created_by, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			id, in.HouseholdID, in.UtilityID, fmtDate(in.PeriodStart), fmtDate(in.PeriodEnd), fmtDate(in.DueDate), in.AmountCents,
			payer, in.InvoiceRef, in.Notes, in.SplitMethod, in.CreatedBy, fmtTS(now))
		if err != nil {
			return err
		}
		for _, sh := range in.Shares {
			paid := 0
			if sh.Paid {
				paid = 1
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO bill_shares (bill_id, participant_id, amount_cents, weight, paid) VALUES (?, ?, ?, ?, ?)`,
				id, sh.ParticipantID, sh.AmountCents, sh.Weight, paid); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM recurring_skips WHERE utility_id = ? AND period_start = ?`,
			in.UtilityID, fmtDate(in.PeriodStart)); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	s.invalidateRecurring(in.HouseholdID)
	return id, nil
}

func (s *Store) UpdateBill(ctx context.Context, householdID, billID string, in NewBill) error {
	if err := validateShares(in); err != nil {
		return err
	}
	err := s.withTx(ctx, func(tx *sql.Tx) error {
		bills, err := s.queryBills(ctx, tx, `WHERE b.household_id = ? AND b.id = ?`, householdID, billID)
		if err != nil {
			return err
		}
		if len(bills) == 0 {
			return ErrNotFound
		}
		bill := bills[0]
		if bill.Cancelled() {
			return ErrCancelled
		}
		var owner string
		err = tx.QueryRowContext(ctx, `SELECT household_id FROM utilities WHERE id = ?`, in.UtilityID).Scan(&owner)
		if errors.Is(err, sql.ErrNoRows) || (err == nil && owner != householdID) {
			return ErrInvalid
		}
		if err != nil {
			return err
		}
		existingParticipants := map[string]bool{}
		for _, sh := range bill.Shares {
			existingParticipants[sh.ParticipantID] = true
		}
		if bill.PaidByParticipantID != "" {
			existingParticipants[bill.PaidByParticipantID] = true
		}
		for _, sh := range in.Shares {
			if existingParticipants[sh.ParticipantID] {
				continue
			}
			ok, err := activeParticipant(ctx, tx, householdID, sh.ParticipantID)
			if err != nil {
				return err
			}
			if !ok {
				return ErrInvalid
			}
		}
		if in.PaidByParticipantID != "" && !existingParticipants[in.PaidByParticipantID] {
			ok, err := activeParticipant(ctx, tx, householdID, in.PaidByParticipantID)
			if err != nil {
				return err
			}
			if !ok {
				return ErrInvalid
			}
		}
		var payer any
		if in.PaidByParticipantID != "" {
			payer = in.PaidByParticipantID
		}
		_, err = tx.ExecContext(ctx, `UPDATE bills SET
			utility_id = ?, period_start = ?, period_end = ?, due_date = ?, amount_cents = ?,
			paid_by_participant_id = ?, invoice_ref = ?, notes = ?, split_method = ?
			WHERE id = ? AND household_id = ?`,
			in.UtilityID, fmtDate(in.PeriodStart), fmtDate(in.PeriodEnd), fmtDate(in.DueDate), in.AmountCents,
			payer, in.InvoiceRef, in.Notes, in.SplitMethod, billID, householdID)
		if err != nil {
			return err
		}
		next := map[string]NewShare{}
		for _, sh := range in.Shares {
			next[sh.ParticipantID] = sh
		}
		prev := map[string]Share{}
		for _, sh := range bill.Shares {
			prev[sh.ParticipantID] = sh
		}
		for id, sh := range prev {
			replacement, ok := next[id]
			if ok && replacement.AmountCents == sh.AmountCents {
				continue
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM share_payments WHERE bill_id = ? AND participant_id = ?`, billID, id); err != nil {
				return err
			}
			if !ok {
				if _, err := tx.ExecContext(ctx, `DELETE FROM bill_shares WHERE bill_id = ? AND participant_id = ?`, billID, id); err != nil {
					return err
				}
			}
		}
		for _, sh := range in.Shares {
			old, exists := prev[sh.ParticipantID]
			paid := 0
			if exists && old.AmountCents == sh.AmountCents && old.Paid {
				paid = 1
			}
			if exists {
				_, err = tx.ExecContext(ctx, `UPDATE bill_shares SET amount_cents = ?, weight = ?, paid = ? WHERE bill_id = ? AND participant_id = ?`,
					sh.AmountCents, sh.Weight, paid, billID, sh.ParticipantID)
			} else {
				_, err = tx.ExecContext(ctx, `INSERT INTO bill_shares (bill_id, participant_id, amount_cents, weight, paid) VALUES (?, ?, ?, ?, ?)`,
					billID, sh.ParticipantID, sh.AmountCents, sh.Weight, paid)
			}
			if err != nil {
				return err
			}
		}
		return nil
	})
	if err == nil {
		s.invalidateRecurring(householdID)
	}
	return err
}

func validateShares(in NewBill) error {
	if in.AmountCents <= 0 {
		return ErrInvalid
	}
	var sum int64
	seen := map[string]bool{}
	for _, sh := range in.Shares {
		if sh.ParticipantID == "" || seen[sh.ParticipantID] || sh.AmountCents < 0 {
			return ErrInvalid
		}
		seen[sh.ParticipantID] = true
		sum += sh.AmountCents
	}
	if sum != in.AmountCents {
		return ErrInvalid
	}
	return nil
}

func activeParticipant(ctx context.Context, q querier, householdID, participantID string) (bool, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM participants WHERE household_id = ? AND id = ? AND active = 1`, householdID, participantID).Scan(&n)
	if err != nil {
		return false, err
	}
	return n == 1, nil
}

func (s *Store) Bills(ctx context.Context, householdID string) ([]Bill, error) {
	return s.queryBills(ctx, s.db, `WHERE b.household_id = ? ORDER BY b.due_date DESC, b.created_at DESC`, householdID)
}

func (s *Store) OpenBillCount(ctx context.Context, householdID string) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `
		SELECT COUNT(*)
		FROM bills b
		WHERE b.household_id = ?
		  AND b.cancelled_at IS NULL
		  AND (
			b.paid_by_participant_id IS NULL
			OR EXISTS (
				SELECT 1 FROM bill_shares s
				WHERE s.bill_id = b.id
				  AND s.paid = 0
				  AND s.participant_id != b.paid_by_participant_id
			)
		  )`, householdID).Scan(&n)
	return n, err
}

func (s *Store) Bill(ctx context.Context, householdID, billID string) (Bill, error) {
	bills, err := s.queryBills(ctx, s.db, `WHERE b.household_id = ? AND b.id = ?`, householdID, billID)
	if err != nil {
		return Bill{}, err
	}
	if len(bills) == 0 {
		return Bill{}, ErrNotFound
	}
	return bills[0], nil
}

func (s *Store) DeleteBill(ctx context.Context, householdID, billID string) error {
	err := s.withTx(ctx, func(tx *sql.Tx) error {
		bills, err := s.queryBills(ctx, tx, `WHERE b.household_id = ? AND b.id = ?`, householdID, billID)
		if err != nil {
			return err
		}
		if len(bills) == 0 {
			return ErrNotFound
		}
		bill := bills[0]
		if bill.Cancelled() {
			return ErrCancelled
		}
		for _, sh := range bill.Shares {
			if sh.Paid || sh.PaidCents > 0 {
				return ErrHasPayments
			}
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM bills WHERE id = ? AND household_id = ?`, billID, householdID); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT OR IGNORE INTO recurring_skips (utility_id, period_start) VALUES (?, ?)`,
			bill.UtilityID, fmtDate(bill.PeriodStart))
		return err
	})
	if err == nil {
		s.invalidateRecurring(householdID)
	}
	return err
}

func (s *Store) CancelBill(ctx context.Context, householdID, billID string) error {
	err := s.withTx(ctx, func(tx *sql.Tx) error {
		bills, err := s.queryBills(ctx, tx, `WHERE b.household_id = ? AND b.id = ?`, householdID, billID)
		if err != nil {
			return err
		}
		if len(bills) == 0 {
			return ErrNotFound
		}
		bill := bills[0]
		if bill.Cancelled() {
			return nil
		}
		hasPaid := bill.PaidByParticipantID != ""
		if !hasPaid {
			for _, sh := range bill.Shares {
				if sh.Paid || sh.PaidCents > 0 {
					hasPaid = true
					break
				}
			}
		}
		if !hasPaid {
			return ErrInvalid
		}
		_, err = tx.ExecContext(ctx, `UPDATE bills SET cancelled_at = ? WHERE id = ? AND household_id = ?`,
			fmtTS(time.Now().UTC()), billID, householdID)
		return err
	})
	if err == nil {
		s.invalidateRecurring(householdID)
	}
	return err
}

func (s *Store) RestoreBill(ctx context.Context, householdID, billID string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE bills SET cancelled_at = NULL WHERE id = ? AND household_id = ?`, billID, householdID)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	s.invalidateRecurring(householdID)
	return nil
}

func (s *Store) MarkProviderPaid(ctx context.Context, householdID, billID, payerID string) error {
	return s.withTx(ctx, func(tx *sql.Tx) error {
		bills, err := s.queryBills(ctx, tx, `WHERE b.household_id = ? AND b.id = ?`, householdID, billID)
		if err != nil {
			return err
		}
		if len(bills) == 0 {
			return ErrNotFound
		}
		bill := bills[0]
		if bill.Cancelled() {
			return ErrCancelled
		}
		if bill.PaidByParticipantID != "" {
			return ErrInvalid
		}
		ok, err := activeParticipant(ctx, tx, householdID, payerID)
		if err != nil {
			return err
		}
		if !ok {
			return ErrInvalid
		}
		res, err := tx.ExecContext(ctx, `UPDATE bills SET paid_by_participant_id = ? WHERE id = ? AND household_id = ? AND paid_by_participant_id IS NULL`, payerID, billID, householdID)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n == 0 {
			return ErrNotFound
		}
		return nil
	})
}

func (b Bill) Status() string {
	if b.Cancelled() {
		return billing.StatusCancelled
	}
	states := make([]billing.ShareState, len(b.Shares))
	for i, sh := range b.Shares {
		states[i] = billing.ShareState{UserID: sh.ParticipantID, AmountCents: sh.AmountCents, PaidCents: settledCents(sh)}
	}
	return billing.DeriveStatus(b.PaidByParticipantID, states)
}

func (b Bill) Debts() []billing.Debt {
	if b.Cancelled() {
		return nil
	}
	states := make([]billing.ShareState, len(b.Shares))
	for i, sh := range b.Shares {
		states[i] = billing.ShareState{UserID: sh.ParticipantID, AmountCents: sh.AmountCents, PaidCents: settledCents(sh)}
	}
	return billing.Debts(b.PaidByParticipantID, states)
}

func settledCents(sh Share) int64 {
	if sh.Paid {
		return sh.AmountCents
	}
	return 0
}

func (s *Store) SetSharePaid(ctx context.Context, householdID, billID, participantID string, paid bool) error {
	return s.withTx(ctx, func(tx *sql.Tx) error {
		var cancelled sql.NullString
		err := tx.QueryRowContext(ctx, `
			SELECT b.cancelled_at
			FROM bill_shares s
			JOIN bills b ON b.id = s.bill_id
			WHERE s.bill_id = ? AND s.participant_id = ? AND b.household_id = ?`, billID, participantID, householdID).Scan(&cancelled)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if cancelled.Valid {
			return ErrCancelled
		}
		flag := 0
		if paid {
			flag = 1
		}
		if _, err := tx.ExecContext(ctx, `UPDATE bill_shares SET paid = ? WHERE bill_id = ? AND participant_id = ?`, flag, billID, participantID); err != nil {
			return err
		}
		if !paid {
			if _, err := tx.ExecContext(ctx, `DELETE FROM share_payments WHERE bill_id = ? AND participant_id = ?`, billID, participantID); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *Store) queryBills(ctx context.Context, q querier, clause string, args ...any) ([]Bill, error) {
	rows, err := q.QueryContext(ctx, billSelect+" "+clause, args...)
	if err != nil {
		return nil, err
	}
	bills, err := readBills(rows)
	if err != nil {
		return nil, err
	}
	if len(bills) == 0 {
		return bills, nil
	}
	if err := attachShares(ctx, q, bills); err != nil {
		return nil, err
	}
	return bills, nil
}

func readBills(rows *sql.Rows) ([]Bill, error) {
	defer rows.Close()
	var out []Bill
	for rows.Next() {
		var b Bill
		var start, end, due, created string
		var payer, cancelled sql.NullString
		if err := rows.Scan(
			&b.ID, &b.HouseholdID, &b.UtilityID, &b.UtilityName, &b.Provider, &b.Category,
			&start, &end, &due, &b.AmountCents,
			&payer, &b.PaidByName,
			&b.InvoiceRef, &b.Notes, &b.SplitMethod, &b.CreatedBy, &created, &cancelled,
		); err != nil {
			return nil, err
		}
		var err error
		if b.PeriodStart, err = parseDate(start); err != nil {
			return nil, err
		}
		if b.PeriodEnd, err = parseDate(end); err != nil {
			return nil, err
		}
		if b.DueDate, err = parseDate(due); err != nil {
			return nil, err
		}
		if b.CreatedAt, err = parseTS(created); err != nil {
			return nil, err
		}
		if cancelled.Valid {
			t, err := parseTS(cancelled.String)
			if err != nil {
				return nil, err
			}
			b.CancelledAt = &t
		}
		if payer.Valid {
			b.PaidByParticipantID = payer.String
		}
		b.Shares = []Share{}
		out = append(out, b)
	}
	return out, rows.Err()
}

func attachShares(ctx context.Context, q querier, bills []Bill) error {
	args := make([]any, len(bills))
	idx := make(map[string]int, len(bills))
	for i, b := range bills {
		args[i] = b.ID
		idx[b.ID] = i
	}
	in := placeholders(len(bills))
	rows, err := q.QueryContext(ctx, `
		SELECT s.bill_id, s.participant_id, p.name, s.amount_cents, s.weight, s.paid
		FROM bill_shares s
		JOIN participants p ON p.id = s.participant_id
		WHERE s.bill_id IN (`+in+`)
		ORDER BY p.name COLLATE NOCASE`, args...)
	if err != nil {
		return err
	}
	for rows.Next() {
		var billID string
		var sh Share
		var paid int
		if err := rows.Scan(&billID, &sh.ParticipantID, &sh.Name, &sh.AmountCents, &sh.Weight, &paid); err != nil {
			rows.Close()
			return err
		}
		i, ok := idx[billID]
		if !ok {
			continue
		}
		sh.Paid = paid == 1
		bills[i].Shares = append(bills[i].Shares, sh)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}

	payRows, err := q.QueryContext(ctx, `
		SELECT bill_id, participant_id, COALESCE(SUM(amount_cents), 0)
		FROM share_payments
		WHERE bill_id IN (`+in+`)
		GROUP BY bill_id, participant_id`, args...)
	if err != nil {
		return err
	}
	defer payRows.Close()
	for payRows.Next() {
		var billID, userID string
		var paid int64
		if err := payRows.Scan(&billID, &userID, &paid); err != nil {
			return err
		}
		i, ok := idx[billID]
		if !ok {
			continue
		}
		for j := range bills[i].Shares {
			if bills[i].Shares[j].ParticipantID == userID {
				bills[i].Shares[j].PaidCents = paid
			}
		}
	}
	return payRows.Err()
}
