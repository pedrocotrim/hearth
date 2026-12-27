package web

import (
	"encoding/csv"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"hearth/internal/billing"
	"hearth/internal/money"
	"hearth/internal/store"
	"hearth/internal/token"
)

func (s *Server) bills(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.mustScope(w, r)
	if !ok {
		return
	}
	if err := s.store.EnsureRecurring(r.Context(), sc.Household.ID, time.Now()); err != nil {
		s.fail(w, r, err)
		return
	}
	bills, err := s.store.Bills(r.Context(), sc.Household.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	filter := normalizeFilter(r.URL.Query().Get("status"))
	if filter != "all" {
		filtered := make([]store.Bill, 0, len(bills))
		for _, bill := range bills {
			if bill.Status() == filter {
				filtered = append(filtered, bill)
			}
		}
		bills = filtered
	}
	sh := s.shell(r, sc, "Bills", "bills")
	v := BillsView{
		Shell:       sh,
		Filter:      filter,
		BillRows:    presentBillRows(bills, sc.SelfID, sc.Household.Currency),
		MonthGroups: groupBillsByMonth(bills, sc.SelfID, sc.Household.Currency),
	}
	s.render(w, http.StatusOK, "app", "bills", sh, v)
}

func (s *Server) exportBillsCSV(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.mustScope(w, r)
	if !ok {
		return
	}
	bills, err := s.store.Bills(r.Context(), sc.Household.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="hearth-bills.csv"`)
	cw := csv.NewWriter(w)
	_ = cw.Write([]string{"Utility", "Provider", "Category", "Period Start", "Period End", "Due Date", "Amount", "Currency", "Paid By", "Status", "Split Method", "Invoice Ref", "Notes", "Cancelled At"})
	for _, b := range bills {
		cancelledAt := ""
		if b.CancelledAt != nil {
			cancelledAt = b.CancelledAt.Format("2006-01-02")
		}
		_ = cw.Write([]string{
			csvCell(b.UtilityName),
			csvCell(b.Provider),
			csvCell(categoryLabel(b.Category)),
			b.PeriodStart.Format("2006-01-02"),
			b.PeriodEnd.Format("2006-01-02"),
			b.DueDate.Format("2006-01-02"),
			money.Input(b.AmountCents),
			sc.Household.Currency,
			csvCell(b.PaidByName),
			b.Status(),
			b.SplitMethod,
			csvCell(b.InvoiceRef),
			csvCell(b.Notes),
			cancelledAt,
		})
	}
	cw.Flush()
}

func csvCell(s string) string {
	if s == "" {
		return ""
	}
	switch s[0] {
	case '=', '+', '-', '@', '\t', '\r':
		return "'" + s
	}
	return s
}

func (s *Server) newBill(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.mustScope(w, r)
	if !ok {
		return
	}
	from := r.URL.Query().Get("from")
	if from == "" {
		s.renderBillForm(w, r, sc, defaultBillForm(), nil, "", http.StatusOK)
		return
	}
	if !token.ValidID(from) {
		http.NotFound(w, r)
		return
	}
	bill, err := s.store.Bill(r.Context(), sc.Household.ID, from)
	if errors.Is(err, store.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.renderBillForm(w, r, sc, formFromBill(bill, true), nil, "", http.StatusOK)
}

func (s *Server) editBill(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.mustScope(w, r)
	if !ok {
		return
	}
	if !sc.owner() {
		http.Error(w, "Only the household owner can edit a bill.", http.StatusForbidden)
		return
	}
	billID := r.PathValue("billID")
	if !token.ValidID(billID) {
		http.NotFound(w, r)
		return
	}
	bill, err := s.store.Bill(r.Context(), sc.Household.ID, billID)
	if errors.Is(err, store.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if bill.Cancelled() {
		s.renderBill(w, r, sc, billID, "Restore this bill before editing it.", http.StatusUnprocessableEntity)
		return
	}
	s.renderBillForm(w, r, sc, formFromBill(bill, false), nil, "", http.StatusOK)
}

func (s *Server) splitFields(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.mustScope(w, r)
	if !ok {
		return
	}
	members, err := s.store.Members(r.Context(), sc.Household.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	people := toPeople(members, sc.User.ID)
	if billID := r.FormValue("bill_id"); token.ValidID(billID) {
		existing, err := s.store.Bill(r.Context(), sc.Household.ID, billID)
		if err == nil {
			people = appendBillParticipants(people, existing)
		}
	}
	form := readBillForm(r, people)
	if err := s.resolveIncludes(r, sc, &form, people, true); err != nil {
		s.fail(w, r, err)
		return
	}
	people = applyIncludeFlags(people, form)
	s.applySplitPreview(&form, people, sc.Household.Currency)
	s.renderPartial(w, "split-fields", SplitFieldsView{
		People:   people,
		Form:     form,
		Currency: sc.Household.Currency,
		Fields:   map[string]string{},
		OOB:      true,
	})
}

func (s *Server) postBill(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.mustScope(w, r)
	if !ok {
		return
	}
	s.saveBill(w, r, sc, "")
}

func (s *Server) postUpdateBill(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.mustScope(w, r)
	if !ok {
		return
	}
	if !sc.owner() {
		http.Error(w, "Only the household owner can edit a bill.", http.StatusForbidden)
		return
	}
	billID := r.PathValue("billID")
	if !token.ValidID(billID) {
		http.NotFound(w, r)
		return
	}
	bill, err := s.store.Bill(r.Context(), sc.Household.ID, billID)
	if errors.Is(err, store.ErrNotFound) {
		http.NotFound(w, r)
		return
	} else if err != nil {
		s.fail(w, r, err)
		return
	}
	if bill.Cancelled() {
		s.renderBill(w, r, sc, billID, "Restore this bill before editing it.", http.StatusUnprocessableEntity)
		return
	}
	s.saveBill(w, r, sc, billID)
}

func (s *Server) saveBill(w http.ResponseWriter, r *http.Request, sc scope, billID string) {
	members, err := s.store.Members(r.Context(), sc.Household.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	utils, err := s.store.Utilities(r.Context(), sc.Household.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	people := toPeople(members, sc.User.ID)
	if billID != "" {
		existing, err := s.store.Bill(r.Context(), sc.Household.ID, billID)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		people = appendBillParticipants(people, existing)
	}
	form := readBillForm(r, people)
	if err := s.resolveIncludes(r, sc, &form, people, false); err != nil {
		s.fail(w, r, err)
		return
	}
	people = applyIncludeFlags(people, form)
	fields := map[string]string{}

	utilityOK := false
	for _, u := range utils {
		if u.ID == form.UtilityID {
			utilityOK = true
			break
		}
	}
	if !utilityOK {
		fields["utility_id"] = "Choose a utility."
	}
	start, startErr := parseDateField(form.PeriodStart)
	end, endErr := parseDateField(form.PeriodEnd)
	due, dueErr := parseDateField(form.DueDate)
	if startErr != nil {
		fields["period_start"] = "Enter a valid date."
	}
	if endErr != nil {
		fields["period_end"] = "Enter a valid date."
	} else if startErr == nil && end.Before(start) {
		fields["period_end"] = "The period can't end before it starts."
	}
	if dueErr != nil {
		fields["due_date"] = "Enter a valid date."
	}
	invoice, invoiceOK := cleanOptional(form.InvoiceRef, 80)
	notes, notesOK := cleanNotes(form.Notes, 500)
	if !invoiceOK {
		fields["invoice_ref"] = "Keep the reference under 80 characters."
	}
	if !notesOK {
		fields["notes"] = "Keep the note under 500 characters."
	}
	if form.PaidBy != "" {
		known := false
		for _, p := range people {
			if p.ID == form.PaidBy {
				known = true
				break
			}
		}
		if !known {
			fields["paid_by"] = "Choose someone in this household."
		}
	}

	var portions []billing.Portion
	total, amountErr := money.Parse(form.Amount)
	if amountErr != nil || total <= 0 {
		fields["amount"] = "Enter an amount greater than zero."
	} else if len(fields) == 0 {
		portions, err = portionsFromForm(form, people, total)
		if err != nil {
			fields["split"] = userSplitError(err, sc.Household.Currency)
		}
	}
	if len(fields) > 0 {
		form.InvoiceRef = invoice
		form.Notes = notes
		if billID != "" {
			form.Editing = true
			form.BillID = billID
		}
		s.renderBillForm(w, r, sc, form, fields, "Check the bill and try again.", http.StatusUnprocessableEntity)
		return
	}

	shares := make([]store.NewShare, len(portions))
	for i, p := range portions {
		shares[i] = store.NewShare{ParticipantID: p.UserID, AmountCents: p.AmountCents, Weight: p.Weight, Paid: billID == "" && form.Paid[p.UserID]}
	}
	in := store.NewBill{
		HouseholdID:         sc.Household.ID,
		UtilityID:           form.UtilityID,
		PeriodStart:         start,
		PeriodEnd:           end,
		DueDate:             due,
		AmountCents:         total,
		PaidByParticipantID: form.PaidBy,
		InvoiceRef:          invoice,
		Notes:               notes,
		SplitMethod:         form.SplitMethod,
		CreatedBy:           sc.User.ID,
		Shares:              shares,
	}
	if billID == "" {
		_, err = s.store.CreateBill(r.Context(), in)
	} else {
		err = s.store.UpdateBill(r.Context(), sc.Household.ID, billID, in)
	}
	if errors.Is(err, store.ErrCancelled) {
		s.renderBill(w, r, sc, billID, "Restore this bill before editing it.", http.StatusUnprocessableEntity)
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if billID == "" {
		s.redirect(w, r, "/bills?notice=bill")
		return
	}
	s.redirect(w, r, "/bills/"+billID+"?notice=edited")
}

func (s *Server) showBill(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.mustScope(w, r)
	if !ok {
		return
	}
	s.renderBill(w, r, sc, r.PathValue("billID"), "", http.StatusOK)
}

func (s *Server) postSharePaid(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.mustScope(w, r)
	if !ok {
		return
	}
	billID := r.PathValue("billID")
	participantID := r.FormValue("participant_id")
	paid := r.FormValue("paid") == "1"
	if !token.ValidID(billID) || !token.ValidID(participantID) {
		http.NotFound(w, r)
		return
	}
	bill, err := s.store.Bill(r.Context(), sc.Household.ID, billID)
	if errors.Is(err, store.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if !sc.owner() && bill.PaidByParticipantID != sc.SelfID && participantID != sc.SelfID {
		http.Error(w, "Only the household owner, the bill payer, or that person can update this share.", http.StatusForbidden)
		return
	}
	err = s.store.SetSharePaid(r.Context(), sc.Household.ID, billID, participantID, paid)
	switch {
	case err == nil:
		notice := "unpaid"
		if paid {
			notice = "paid"
		}
		s.redirect(w, r, "/bills/"+billID+"?notice="+notice)
	case errors.Is(err, store.ErrCancelled):
		s.renderBill(w, r, sc, billID, "Restore this bill before changing payments.", http.StatusUnprocessableEntity)
	case errors.Is(err, store.ErrNotFound):
		http.NotFound(w, r)
	default:
		s.fail(w, r, err)
	}
}

func (s *Server) postProviderPaid(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.mustScope(w, r)
	if !ok {
		return
	}
	billID := r.PathValue("billID")
	payerID := r.FormValue("payer_id")
	if !token.ValidID(billID) || !token.ValidID(payerID) {
		http.NotFound(w, r)
		return
	}
	err := s.store.MarkProviderPaid(r.Context(), sc.Household.ID, billID, payerID)
	switch {
	case err == nil:
		s.redirect(w, r, "/bills/"+billID+"?notice=provider")
	case errors.Is(err, store.ErrCancelled):
		s.renderBill(w, r, sc, billID, "Restore this bill before changing payments.", http.StatusUnprocessableEntity)
	case errors.Is(err, store.ErrNotFound):
		http.NotFound(w, r)
	case errors.Is(err, store.ErrInvalid):
		s.renderBill(w, r, sc, billID, "Choose someone in this household.", http.StatusUnprocessableEntity)
	default:
		s.fail(w, r, err)
	}
}

func (s *Server) postCancelBill(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.mustScope(w, r)
	if !ok {
		return
	}
	billID := r.PathValue("billID")
	if !token.ValidID(billID) {
		http.NotFound(w, r)
		return
	}
	bill, err := s.store.Bill(r.Context(), sc.Household.ID, billID)
	if errors.Is(err, store.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if bill.CreatedBy != sc.User.ID && !sc.owner() {
		s.renderBill(w, r, sc, billID, "Only the person who recorded this bill, or an owner, can cancel it.", http.StatusUnprocessableEntity)
		return
	}
	err = s.store.CancelBill(r.Context(), sc.Household.ID, billID)
	switch {
	case err == nil:
		s.redirect(w, r, "/bills/"+billID+"?notice=cancelled")
	case errors.Is(err, store.ErrInvalid):
		s.renderBill(w, r, sc, billID, "Only paid bills can be marked as cancelled or reimbursed.", http.StatusUnprocessableEntity)
	case errors.Is(err, store.ErrNotFound):
		http.NotFound(w, r)
	default:
		s.fail(w, r, err)
	}
}

func (s *Server) postRestoreBill(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.mustScope(w, r)
	if !ok {
		return
	}
	billID := r.PathValue("billID")
	if !token.ValidID(billID) {
		http.NotFound(w, r)
		return
	}
	bill, err := s.store.Bill(r.Context(), sc.Household.ID, billID)
	if errors.Is(err, store.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if bill.CreatedBy != sc.User.ID && !sc.owner() {
		s.renderBill(w, r, sc, billID, "Only the person who recorded this bill, or an owner, can restore it.", http.StatusUnprocessableEntity)
		return
	}
	err = s.store.RestoreBill(r.Context(), sc.Household.ID, billID)
	switch {
	case err == nil:
		s.redirect(w, r, "/bills/"+billID+"?notice=restored")
	case errors.Is(err, store.ErrNotFound):
		http.NotFound(w, r)
	default:
		s.fail(w, r, err)
	}
}

func (s *Server) postDeleteBill(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.mustScope(w, r)
	if !ok {
		return
	}
	billID := r.PathValue("billID")
	if !token.ValidID(billID) {
		http.NotFound(w, r)
		return
	}
	bill, err := s.store.Bill(r.Context(), sc.Household.ID, billID)
	if errors.Is(err, store.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if bill.CreatedBy != sc.User.ID && !sc.owner() {
		s.renderBill(w, r, sc, billID, "Only the person who recorded this bill, or an owner, can delete it.", http.StatusUnprocessableEntity)
		return
	}
	err = s.store.DeleteBill(r.Context(), sc.Household.ID, billID)
	switch {
	case err == nil:
		s.redirect(w, r, "/bills?notice=deleted")
	case errors.Is(err, store.ErrCancelled):
		s.renderBill(w, r, sc, billID, "Cancelled bills stay in the ledger.", http.StatusUnprocessableEntity)
	case errors.Is(err, store.ErrHasPayments):
		s.renderBill(w, r, sc, billID, "Payments are already recorded, so this bill stays in the ledger.", http.StatusUnprocessableEntity)
	case errors.Is(err, store.ErrNotFound):
		http.NotFound(w, r)
	default:
		s.fail(w, r, err)
	}
}

func (s *Server) renderBillForm(w http.ResponseWriter, r *http.Request, sc scope, form BillForm, fields map[string]string, errMsg string, status int) {
	utils, err := s.store.Utilities(r.Context(), sc.Household.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if len(utils) == 0 && status == http.StatusOK {
		s.redirect(w, r, "/utilities?notice=need-utility")
		return
	}
	members, err := s.store.Members(r.Context(), sc.Household.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	people := toPeople(members, sc.User.ID)
	if form.Editing && form.BillID != "" {
		existing, err := s.store.Bill(r.Context(), sc.Household.ID, form.BillID)
		if err == nil {
			people = appendBillParticipants(people, existing)
		}
	}
	if err := s.resolveIncludes(r, sc, &form, people, false); err != nil {
		s.fail(w, r, err)
		return
	}
	people = applyIncludeFlags(people, form)
	if form.Weights == nil {
		form.Weights = map[string]string{}
	}
	if form.Amounts == nil {
		form.Amounts = map[string]string{}
	}
	if form.SplitMethod == "" {
		form.SplitMethod = "equal"
	}
	s.applySplitPreview(&form, people, sc.Household.Currency)
	title := "Record a bill"
	if form.Editing {
		title = "Edit bill"
	}
	if fields == nil {
		fields = map[string]string{}
	}
	sh := s.shell(r, sc, title, "bills")
	sh.Error = errMsg
	v := BillFormView{
		Shell:     sh,
		Utilities: utilityOptions(utils),
		People:    people,
		Form:      form,
		Fields:    fields,
	}
	s.render(w, status, "app", "bill-new", sh, v)
}

func (s *Server) renderBill(w http.ResponseWriter, r *http.Request, sc scope, billID, errMsg string, status int) {
	if !token.ValidID(billID) {
		http.NotFound(w, r)
		return
	}
	bill, err := s.store.Bill(r.Context(), sc.Household.ID, billID)
	if errors.Is(err, store.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	members, err := s.store.Members(r.Context(), sc.Household.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	hasPaidShares := false
	for _, sh := range bill.Shares {
		if sh.Paid || sh.PaidCents > 0 {
			hasPaidShares = true
			break
		}
	}
	isManager := bill.CreatedBy == sc.User.ID || sc.owner()
	canDelete := !bill.Cancelled() && !hasPaidShares && isManager
	canCancel := !bill.Cancelled() && (bill.PaidByParticipantID != "" || hasPaidShares) && isManager
	canRestore := bill.Cancelled() && isManager
	canManageShares := sc.owner() || bill.PaidByParticipantID == sc.SelfID
	sh := s.shell(r, sc, bill.UtilityName, "bills")
	sh.Error = errMsg
	v := BillShowView{
		Shell:  sh,
		People: toPeople(members, sc.User.ID),
		Bill:   presentBill(bill, sc.SelfID, sc.Household.Currency, canDelete, canCancel, canRestore, canManageShares),
	}
	s.render(w, status, "app", "bill-show", sh, v)
}

func (s *Server) applySplitPreview(form *BillForm, people []Person, currency string) {
	form.Preview = nil
	form.PreviewError = ""
	if strings.TrimSpace(form.Amount) == "" {
		return
	}
	total, err := money.Parse(form.Amount)
	if err != nil || total <= 0 {
		form.PreviewError = "Enter an amount to preview the split."
		return
	}
	portions, err := portionsFromForm(*form, people, total)
	if err != nil {
		form.PreviewError = userSplitError(err, currency)
		return
	}
	names := map[string]string{}
	for _, p := range people {
		names[p.ID] = p.Name
	}
	for _, p := range portions {
		form.Preview = append(form.Preview, SharePreview{
			Name:   names[p.UserID],
			Amount: money.Format(p.AmountCents, currency),
		})
	}
	sort.Slice(form.Preview, func(i, j int) bool {
		return form.Preview[i].Name < form.Preview[j].Name
	})
}

func readBillForm(r *http.Request, people []Person) BillForm {
	form := BillForm{
		Editing:     r.FormValue("editing") == "1",
		UtilityID:   r.FormValue("utility_id"),
		PeriodStart: r.FormValue("period_start"),
		PeriodEnd:   r.FormValue("period_end"),
		DueDate:     r.FormValue("due_date"),
		Amount:      r.FormValue("amount"),
		PaidBy:      r.FormValue("paid_by"),
		InvoiceRef:  r.FormValue("invoice_ref"),
		Notes:       r.FormValue("notes"),
		SplitMethod: r.FormValue("split_method"),
		Weights:     map[string]string{},
		Amounts:     map[string]string{},
	}
	if form.SplitMethod == "" {
		form.SplitMethod = "equal"
	}
	form.IncludesSent = r.FormValue("includes_sent") == "1"
	form.AppliedUtility = r.FormValue("applied_utility")
	form.Include = map[string]bool{}
	form.Paid = map[string]bool{}
	for _, p := range people {
		if v := r.FormValue("weight_" + p.ID); v != "" {
			form.Weights[p.ID] = v
		}
		if v := r.FormValue("amount_" + p.ID); v != "" {
			form.Amounts[p.ID] = v
		}
		if r.FormValue("include_"+p.ID) == "1" {
			form.Include[p.ID] = true
		}
		if r.FormValue("paid_"+p.ID) == "1" {
			form.Paid[p.ID] = true
		}
	}
	return form
}

func (s *Server) resolveIncludes(r *http.Request, sc scope, form *BillForm, people []Person, utilityChanged bool) error {
	exempt := map[string]struct{}{}
	if token.ValidID(form.UtilityID) {
		var err error
		exempt, err = s.store.ExemptionSet(r.Context(), sc.Household.ID, form.UtilityID)
		if err != nil {
			return err
		}
	}
	reapply := !form.IncludesSent || (utilityChanged && form.AppliedUtility != form.UtilityID)
	if reapply {
		form.Include = map[string]bool{}
		for _, p := range people {
			_, skip := exempt[p.ID]
			form.Include[p.ID] = !skip
		}
		form.IncludesSent = true
		form.AppliedUtility = form.UtilityID
	}
	return nil
}

func applyIncludeFlags(people []Person, form BillForm) []Person {
	out := make([]Person, len(people))
	for i, p := range people {
		p.Included = !form.IncludesSent || form.Include[p.ID]
		out[i] = p
	}
	return out
}

func appendBillParticipants(people []Person, b store.Bill) []Person {
	seen := make(map[string]bool, len(people))
	for _, p := range people {
		seen[p.ID] = true
	}
	for _, sh := range b.Shares {
		if !seen[sh.ParticipantID] {
			seen[sh.ParticipantID] = true
			people = append(people, Person{
				ID:       sh.ParticipantID,
				Name:     sh.Name,
				Inactive: true,
			})
		}
	}
	if b.PaidByParticipantID != "" && !seen[b.PaidByParticipantID] {
		people = append(people, Person{
			ID:       b.PaidByParticipantID,
			Name:     b.PaidByName,
			Inactive: true,
		})
	}
	return people
}

func includedPeople(form BillForm, people []Person) []Person {
	if !form.IncludesSent {
		return people
	}
	out := make([]Person, 0, len(people))
	for _, p := range people {
		if form.Include[p.ID] {
			out = append(out, p)
		}
	}
	return out
}

func formFromBill(b store.Bill, copyNext bool) BillForm {
	start, end, due := b.PeriodStart, b.PeriodEnd, b.DueDate
	if copyNext {
		start, end, due = adjacentPeriod(start, end, due)
	}
	form := BillForm{
		UtilityID:      b.UtilityID,
		PeriodStart:    start.Format("2006-01-02"),
		PeriodEnd:      end.Format("2006-01-02"),
		DueDate:        due.Format("2006-01-02"),
		Amount:         money.Input(b.AmountCents),
		Notes:          b.Notes,
		SplitMethod:    b.SplitMethod,
		IncludesSent:   true,
		AppliedUtility: b.UtilityID,
		Include:        map[string]bool{},
		Paid:           map[string]bool{},
		Weights:        map[string]string{},
		Amounts:        map[string]string{},
	}
	if !copyNext {
		form.Editing = true
		form.BillID = b.ID
		form.PaidBy = b.PaidByParticipantID
		form.InvoiceRef = b.InvoiceRef
	}
	for _, sh := range b.Shares {
		form.Include[sh.ParticipantID] = true
		if sh.Weight > 0 {
			form.Weights[sh.ParticipantID] = strconv.Itoa(sh.Weight)
		}
		form.Amounts[sh.ParticipantID] = money.Input(sh.AmountCents)
	}
	return form
}

func adjacentPeriod(start, end, due time.Time) (time.Time, time.Time, time.Time) {
	start = time.Date(start.Year(), start.Month(), start.Day(), 0, 0, 0, 0, start.Location())
	end = time.Date(end.Year(), end.Month(), end.Day(), 0, 0, 0, 0, end.Location())
	due = time.Date(due.Year(), due.Month(), due.Day(), 0, 0, 0, 0, due.Location())
	span := int(end.Sub(start).Round(24*time.Hour) / (24 * time.Hour))
	nextStart := end.AddDate(0, 0, 1)
	shift := int(nextStart.Sub(start).Round(24*time.Hour) / (24 * time.Hour))
	return nextStart, nextStart.AddDate(0, 0, span), due.AddDate(0, 0, shift)
}

func defaultBillForm() BillForm {
	now := time.Now()
	start := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.Local)
	end := start.AddDate(0, 1, -1)
	due := now.AddDate(0, 0, 10)
	return BillForm{
		PeriodStart: start.Format("2006-01-02"),
		PeriodEnd:   end.Format("2006-01-02"),
		DueDate:     due.Format("2006-01-02"),
		SplitMethod: "equal",
		Weights:     map[string]string{},
		Amounts:     map[string]string{},
	}
}

func portionsFromForm(form BillForm, people []Person, total int64) ([]billing.Portion, error) {
	people = includedPeople(form, people)
	switch form.SplitMethod {
	case "equal":
		ids := make([]string, len(people))
		for i, p := range people {
			ids[i] = p.ID
		}
		return billing.SplitEqual(total, ids)
	case "weights":
		parts := make([]billing.Portion, len(people))
		for i, p := range people {
			raw := strings.TrimSpace(form.Weights[p.ID])
			if raw == "" {
				raw = "1"
			}
			weight, err := strconv.Atoi(raw)
			if err != nil || weight < 0 || weight > 100 {
				return nil, errors.New("enter weights from 0 to 100")
			}
			parts[i] = billing.Portion{UserID: p.ID, Weight: weight}
		}
		return billing.SplitWeighted(total, parts)
	case "amounts":
		parts := make([]billing.Portion, len(people))
		for i, p := range people {
			cents, err := money.ParseOptional(form.Amounts[p.ID])
			if err != nil {
				return nil, err
			}
			parts[i] = billing.Portion{UserID: p.ID, AmountCents: cents}
		}
		return billing.SplitFixed(total, parts)
	default:
		return nil, errors.New("choose how to split the bill")
	}
}

func userSplitError(err error, currency string) string {
	var mismatch billing.SumMismatchError
	if errors.As(err, &mismatch) {
		return fmt.Sprintf("Shares add up to %s. The bill is %s.", money.Format(mismatch.Got, currency), money.Format(mismatch.Want, currency))
	}
	return err.Error()
}

func normalizeFilter(status string) string {
	switch status {
	case "unpaid", "open", "settled", "cancelled":
		return status
	default:
		return "all"
	}
}
