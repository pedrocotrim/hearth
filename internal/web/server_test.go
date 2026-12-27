package web_test

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"hearth/internal/config"
	"hearth/internal/store"
	"hearth/internal/web"
)

func TestRegisterRejectsShortPassword(t *testing.T) {
	ts, _ := newServer(t)
	b := newBrowser(t, ts.URL)
	status, body, _ := b.get("/register")
	if status != http.StatusOK {
		t.Fatalf("status %d", status)
	}
	status, body, _ = b.post("/register", url.Values{
		"_csrf":    {csrf(t, body)},
		"name":     {"Ana"},
		"email":    {"ana@example.com"},
		"password": {"short"},
	})
	if status != http.StatusUnprocessableEntity || !strings.Contains(body, "at least 10") {
		t.Fatalf("status %d body %s", status, body)
	}
}

func TestHouseholdBillFlow(t *testing.T) {
	ts, st := newServer(t)
	ana := newBrowser(t, ts.URL)
	ana.register("Ana", "ana@example.com")
	_, home := ana.followPath("/")
	ana.submit("/households", url.Values{
		"_csrf":    {csrf(t, home)},
		"name":     {"Home"},
		"currency": {"USD"},
	}, "Household created.")

	status, body, _ := ana.get("/utilities")
	if status != http.StatusOK {
		t.Fatal(status)
	}
	ana.submit("/utilities", url.Values{
		"_csrf":    {csrf(t, body)},
		"name":     {"Electricity"},
		"provider": {"City Power"},
		"category": {"electric"},
	}, "Utility added.")

	luis := newBrowser(t, ts.URL)
	luis.register("Luis", "luis@example.com")

	status, body, _ = ana.get("/members")
	ana.submit("/members/invite", url.Values{
		"_csrf": {csrf(t, body)},
		"email": {"luis@example.com"},
	}, "Invite created")
	invite := cookieValue(t, ana, "hearth_invite")

	status, body, _ = luis.get("/invites/" + invite)
	if !strings.Contains(body, "Join Home") {
		t.Fatalf("invite page:\n%s", body)
	}
	luis.submit("/invites/"+invite+"/accept", url.Values{"_csrf": {csrf(t, body)}}, "joined the household")

	status, body, _ = ana.get("/members")
	if status != http.StatusOK || !strings.Contains(body, "Luis") {
		t.Fatalf("members %d\n%s", status, body)
	}

	ctx := context.Background()
	owner, err := st.UserByEmail(ctx, "ana@example.com")
	if err != nil {
		t.Fatal(err)
	}
	homes, err := st.ListHouseholds(ctx, owner.ID)
	if err != nil || len(homes) != 1 {
		t.Fatal(err, len(homes))
	}
	utils, err := st.Utilities(ctx, homes[0].ID)
	if err != nil || len(utils) != 1 {
		t.Fatal(err, len(utils))
	}
	debtor, err := st.UserByEmail(ctx, "luis@example.com")
	if err != nil {
		t.Fatal(err)
	}
	members, err := st.Members(ctx, homes[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	var anaPart, luisPart string
	for _, m := range members {
		if m.UserID == owner.ID {
			anaPart = m.ParticipantID
		}
		if m.UserID == debtor.ID {
			luisPart = m.ParticipantID
		}
	}
	if anaPart == "" || luisPart == "" {
		t.Fatalf("participants ana=%s luis=%s", anaPart, luisPart)
	}

	status, body, _ = ana.get("/bills/new")
	if !strings.Contains(body, `class="back-link" href="/bills"`) ||
		!strings.Contains(body, `<svg viewBox="0 0 24 24" aria-hidden="true">`) ||
		strings.Index(body, `class="back-link" href="/bills"`) > strings.Index(body, "<h1>Record a bill</h1>") {
		t.Fatalf("new bill form has no back arrow:\n%s", body)
	}
	ana.submit("/bills", url.Values{
		"_csrf":        {csrf(t, body)},
		"utility_id":   {utils[0].ID},
		"period_start": {"2026-10-01"},
		"period_end":   {"2026-10-31"},
		"due_date":     {"2026-11-10"},
		"amount":       {"100.00"},
		"paid_by":      {anaPart},
		"split_method": {"equal"},
	}, "Bill recorded.")

	_, home = ana.followPath("/")
	if !strings.Contains(home, "Luis owes Ana") || !strings.Contains(home, "$50.00") ||
		!strings.Contains(home, "City Power") {
		t.Fatalf("ledger:\n%s", home)
	}
	parentAt := strings.Index(home, `<li class="yours">`)
	itemListAt := strings.Index(home, `<ul class="balance-items">`)
	debtAt := strings.Index(home, "City Power")
	if parentAt < 0 || itemListAt < parentAt || debtAt < itemListAt {
		t.Fatalf("bill item is not nested inside the existing who-owes-whom list item:\n%s", home)
	}
	if strings.Contains(home, "Outstanding by bill") {
		t.Fatalf("ledger has an extra itemized section:\n%s", home)
	}

	bills, err := st.Bills(ctx, homes[0].ID)
	if err != nil || len(bills) != 1 {
		t.Fatal(err, len(bills))
	}
	_, list := luis.followPath("/bills")
	if !strings.Contains(list, "You owe $50.00") {
		t.Fatalf("luis bills:\n%s", list)
	}
	if strings.Contains(list, `class="back-link"`) {
		t.Fatalf("bills list unexpectedly has a back link:\n%s", list)
	}
	_, billPage := luis.followPath("/bills/" + bills[0].ID)
	if !strings.Contains(billPage, `class="back-link" href="/bills"`) ||
		!strings.Contains(billPage, `<svg viewBox="0 0 24 24" aria-hidden="true">`) ||
		strings.Index(billPage, `class="back-link" href="/bills"`) > strings.Index(billPage, "<h1>Electricity</h1>") {
		t.Fatalf("bill detail has no back arrow:\n%s", billPage)
	}
	luis.submit("/bills/"+bills[0].ID+"/paid", url.Values{
		"_csrf":          {csrf(t, billPage)},
		"participant_id": {luisPart},
		"paid":           {"1"},
	}, "marked as paid")

	_, settled := ana.followPath("/")
	if !strings.Contains(settled, "Everyone is square.") || strings.Contains(settled, "Luis owes Ana") || strings.Contains(settled, "City Power") {
		t.Fatalf("settled ledger:\n%s", settled)
	}
	_, finalBill := ana.followPath("/bills/" + bills[0].ID)
	if !strings.Contains(finalBill, "Settled") {
		t.Fatalf("final bill:\n%s", finalBill)
	}
}

func TestGuestIsExemptFromUtility(t *testing.T) {
	ts, st := newServer(t)
	ana := newBrowser(t, ts.URL)
	ana.register("Ana", "ana@example.com")
	_, home := ana.followPath("/")
	ana.submit("/households", url.Values{
		"_csrf":    {csrf(t, home)},
		"name":     {"Home"},
		"currency": {"USD"},
	}, "Household created.")

	ctx := context.Background()
	owner, err := st.UserByEmail(ctx, "ana@example.com")
	if err != nil {
		t.Fatal(err)
	}
	homes, err := st.ListHouseholds(ctx, owner.ID)
	if err != nil || len(homes) != 1 {
		t.Fatal(err)
	}
	members, err := st.Members(ctx, homes[0].ID)
	if err != nil || len(members) != 1 {
		t.Fatal(err, len(members))
	}

	_, page := ana.followPath("/members")
	ana.submit("/members/participants", url.Values{
		"_csrf": {csrf(t, page)},
		"name":  {"Kid"},
	}, "without an account")
	members, err = st.Members(ctx, homes[0].ID)
	if err != nil || len(members) != 2 {
		t.Fatal(err, len(members))
	}
	var anaPart, kid string
	for _, m := range members {
		if m.Name == "Ana" {
			anaPart = m.ParticipantID
		}
		if m.Name == "Kid" {
			kid = m.ParticipantID
		}
	}
	_, page = ana.followPath("/utilities")
	ana.submit("/utilities", url.Values{
		"_csrf":              {csrf(t, page)},
		"name":               {"Internet"},
		"category":           {"internet"},
		"includes_sent":      {"1"},
		"include_" + anaPart: {"1"},
	}, "Utility added.")
	utils, err := st.Utilities(ctx, homes[0].ID)
	if err != nil || len(utils) != 1 {
		t.Fatal(err)
	}
	_, utilityPage, _ := ana.get("/utilities")
	if strings.Contains(utilityPage, "Save defaults") || strings.Contains(utilityPage, "Save repeat") ||
		!strings.Contains(utilityPage, `hx-post="/utilities/`+utils[0].ID+`/exemptions"`) ||
		!strings.Contains(utilityPage, `hx-post="/utilities/`+utils[0].ID+`/repeat"`) {
		t.Fatalf("utility settings do not autosave:\n%s", utilityPage)
	}
	status, body, _ := ana.postHX("/utilities/"+utils[0].ID+"/exemptions", url.Values{
		"_csrf":          {csrf(t, utilityPage)},
		"includes_sent":  {"1"},
		"include_" + kid: {"1"},
	})
	if status != http.StatusOK || body != "" {
		t.Fatalf("autosave exemptions %d %q", status, body)
	}
	exempt, err := st.ExemptionSet(ctx, homes[0].ID, utils[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := exempt[anaPart]; !ok {
		t.Fatalf("ana should now be excluded: %v", exempt)
	}
	status, body, _ = ana.get("/bills/split-fields?utility_id=" + utils[0].ID + "&amount=10.00&split_method=equal")
	if status != http.StatusOK || strings.Contains(body, ">Ana<") || !strings.Contains(body, ">Kid<") {
		t.Fatalf("split preview %d\n%s", status, body)
	}
}

func TestPayerCopyAndOwnerEdit(t *testing.T) {
	ts, st := newServer(t)
	ana := newBrowser(t, ts.URL)
	ana.register("Ana", "ana@example.com")
	_, home := ana.followPath("/")
	ana.submit("/households", url.Values{
		"_csrf":    {csrf(t, home)},
		"name":     {"Home"},
		"currency": {"USD"},
	}, "Household created.")

	_, page := ana.followPath("/members")
	ana.submit("/members/participants", url.Values{
		"_csrf": {csrf(t, page)},
		"name":  {"Kid"},
	}, "without an account")

	ctx := context.Background()
	owner, err := st.UserByEmail(ctx, "ana@example.com")
	if err != nil {
		t.Fatal(err)
	}
	homes, err := st.ListHouseholds(ctx, owner.ID)
	if err != nil || len(homes) != 1 {
		t.Fatal(err, len(homes))
	}
	members, err := st.Members(ctx, homes[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	var anaPart, kid string
	for _, m := range members {
		if m.Name == "Ana" {
			anaPart = m.ParticipantID
		}
		if m.Name == "Kid" {
			kid = m.ParticipantID
		}
	}
	_, page = ana.followPath("/utilities")
	ana.submit("/utilities", url.Values{
		"_csrf":    {csrf(t, page)},
		"name":     {"Electricity"},
		"category": {"electric"},
	}, "Utility added.")
	utils, err := st.Utilities(ctx, homes[0].ID)
	if err != nil || len(utils) != 1 {
		t.Fatal(err, len(utils))
	}
	_, page = ana.followPath("/bills/new")
	ana.submit("/bills", url.Values{
		"_csrf":              {csrf(t, page)},
		"utility_id":         {utils[0].ID},
		"period_start":       {"2026-10-01"},
		"period_end":         {"2026-10-31"},
		"due_date":           {"2026-11-10"},
		"amount":             {"10.00"},
		"paid_by":            {kid},
		"split_method":       {"equal"},
		"includes_sent":      {"1"},
		"include_" + anaPart: {"1"},
	}, "Bill recorded.")
	_, home = ana.followPath("/")
	if !strings.Contains(home, "Ana owes Kid") || !strings.Contains(home, "$10.00") {
		t.Fatalf("ledger:\n%s", home)
	}
	bills, err := st.Bills(ctx, homes[0].ID)
	if err != nil || len(bills) != 1 {
		t.Fatal(err, len(bills))
	}
	_, billPage := ana.followPath("/bills/" + bills[0].ID)
	if !strings.Contains(billPage, "Copy") || !strings.Contains(billPage, "Edit") {
		t.Fatalf("bill actions:\n%s", billPage)
	}
	ana.submit("/bills/"+bills[0].ID+"/paid", url.Values{
		"_csrf":          {csrf(t, billPage)},
		"participant_id": {anaPart},
		"paid":           {"1"},
	}, "marked as paid")

	_, copyPage := ana.followPath("/bills/new?from=" + bills[0].ID)
	for _, want := range []string{`value="2026-11-01"`, `value="2026-12-01"`, `value="2026-12-11"`} {
		if !strings.Contains(copyPage, want) {
			t.Fatalf("copy form missing %s\n%s", want, copyPage)
		}
	}
	if strings.Contains(copyPage, `name="paid_`+anaPart+`" value="1" checked`) {
		t.Fatalf("copy kept a paid mark\n%s", copyPage)
	}

	luis := newBrowser(t, ts.URL)
	luis.register("Luis", "luis@example.com")
	_, membersPage := ana.followPath("/members")
	ana.submit("/members/invite", url.Values{
		"_csrf": {csrf(t, membersPage)},
		"email": {"luis@example.com"},
	}, "Invite created")
	invite := cookieValue(t, ana, "hearth_invite")
	_, invitePage := luis.followPath("/invites/" + invite)
	luis.submit("/invites/"+invite+"/accept", url.Values{"_csrf": {csrf(t, invitePage)}}, "joined the household")

	status, body, _ := luis.get("/bills/" + bills[0].ID + "/edit")
	if status != http.StatusForbidden || !strings.Contains(body, "household owner") {
		t.Fatalf("luis edit %d\n%s", status, body)
	}
	_, luisBill := luis.followPath("/bills/" + bills[0].ID)
	_, luisUtilities := luis.followPath("/utilities")
	if strings.Contains(luisUtilities, "Edit utility") {
		t.Fatalf("non-owner utility page exposes edit controls:\n%s", luisUtilities)
	}
	status, body, _ = luis.post("/bills/"+bills[0].ID, url.Values{
		"_csrf": {csrf(t, luisBill)},
	})
	if status != http.StatusForbidden {
		t.Fatalf("luis save %d\n%s", status, body)
	}
	status, body, _ = luis.get("/utilities/" + utils[0].ID + "/edit")
	if status != http.StatusForbidden {
		t.Fatalf("luis utility edit %d\n%s", status, body)
	}
	status, body, _ = luis.post("/utilities/"+utils[0].ID, url.Values{
		"_csrf":    {csrf(t, luisBill)},
		"name":     {"Power"},
		"provider": {"Grid Works"},
		"category": {"internet"},
	})
	if status != http.StatusForbidden {
		t.Fatalf("luis utility save %d\n%s", status, body)
	}

	_, editPage := ana.followPath("/bills/" + bills[0].ID + "/edit")
	if !strings.Contains(editPage, "Edit bill") || !strings.Contains(editPage, `class="back-link" href="/bills"`) ||
		!strings.Contains(editPage, `<svg viewBox="0 0 24 24" aria-hidden="true">`) ||
		strings.Index(editPage, `class="back-link" href="/bills"`) > strings.Index(editPage, "<h1>Edit bill</h1>") {
		t.Fatalf("edit page:\n%s", editPage)
	}
	ana.submit("/bills/"+bills[0].ID, url.Values{
		"_csrf":              {csrf(t, editPage)},
		"utility_id":         {utils[0].ID},
		"period_start":       {"2026-10-01"},
		"period_end":         {"2026-10-31"},
		"due_date":           {"2026-11-10"},
		"amount":             {"20.00"},
		"paid_by":            {kid},
		"split_method":       {"equal"},
		"includes_sent":      {"1"},
		"include_" + anaPart: {"1"},
		"editing":            {"1"},
	}, "Bill updated.")
	_, updated := ana.followPath("/bills/" + bills[0].ID)
	if strings.Contains(updated, "Settled") {
		t.Fatalf("changed share stayed paid\n%s", updated)
	}
	_, utilityEdit := ana.followPath("/utilities/" + utils[0].ID + "/edit")
	ana.submit("/utilities/"+utils[0].ID, url.Values{
		"_csrf":    {csrf(t, utilityEdit)},
		"name":     {"Power"},
		"provider": {"Grid Works"},
		"category": {"internet"},
	}, "Utility updated.")
	_, updatedBill := ana.followPath("/bills/" + bills[0].ID)
	if !strings.Contains(updatedBill, "<h1>Power</h1>") || !strings.Contains(updatedBill, "Internet · Grid Works") {
		t.Fatalf("existing bill did not reflect utility update:\n%s", updatedBill)
	}
}

func TestProviderPaymentAndMonthlyRepeatHTTP(t *testing.T) {
	ts, st := newServer(t)
	ana := newBrowser(t, ts.URL)
	ana.register("Ana", "ana@example.com")
	_, page := ana.followPath("/")
	ana.submit("/households", url.Values{
		"_csrf":    {csrf(t, page)},
		"name":     {"Home"},
		"currency": {"USD"},
	}, "Household created.")

	ctx := context.Background()
	owner, err := st.UserByEmail(ctx, "ana@example.com")
	if err != nil {
		t.Fatal(err)
	}
	homes, err := st.ListHouseholds(ctx, owner.ID)
	if err != nil || len(homes) != 1 {
		t.Fatal(err, len(homes))
	}
	members, err := st.Members(ctx, homes[0].ID)
	if err != nil || len(members) != 1 {
		t.Fatal(err, len(members))
	}
	payer, err := st.AddParticipant(ctx, homes[0].ID, "Payer", "")
	if err != nil {
		t.Fatal(err)
	}
	util, err := st.CreateUtility(ctx, homes[0].ID, "Electricity", "", "electric")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	start := time.Date(now.Year(), now.Month()-2, 1, 0, 0, 0, 0, time.Local)
	end := start.AddDate(0, 1, -1)
	billID, err := st.CreateBill(ctx, store.NewBill{
		HouseholdID: homes[0].ID,
		UtilityID:   util.ID,
		PeriodStart: start,
		PeriodEnd:   end,
		DueDate:     end.AddDate(0, 0, 10),
		AmountCents: 10000,
		SplitMethod: "equal",
		CreatedBy:   owner.ID,
		Shares: []store.NewShare{
			{ParticipantID: members[0].ParticipantID, AmountCents: 10000},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	_, billPage := ana.followPath("/bills/" + billID)
	ana.submit("/bills/"+billID+"/pay-provider", url.Values{
		"_csrf":    {csrf(t, billPage)},
		"payer_id": {payer},
	}, "Recorded who paid the provider.")
	bill, err := st.Bill(ctx, homes[0].ID, billID)
	if err != nil {
		t.Fatal(err)
	}
	debts := bill.Debts()
	if len(debts) != 1 || debts[0].FromID != members[0].ParticipantID || debts[0].ToID != payer || debts[0].Cents != 10000 {
		t.Fatalf("debts %+v", debts)
	}

	_, utilitiesPage := ana.followPath("/utilities")
	if strings.Contains(utilitiesPage, "Save defaults") || strings.Contains(utilitiesPage, "Save repeat") {
		t.Fatalf("utility settings still require save buttons:\n%s", utilitiesPage)
	}
	status, body, _ := ana.postHX("/utilities/"+util.ID+"/repeat", url.Values{
		"_csrf":   {csrf(t, utilitiesPage)},
		"repeats": {"1"},
	})
	if status != http.StatusOK || body != "" {
		t.Fatalf("repeat autosave %d %q", status, body)
	}
	utils, err := st.Utilities(ctx, homes[0].ID)
	if err != nil || len(utils) != 1 || !utils[0].Repeats {
		t.Fatalf("repeat setting not saved: %+v %v", utils, err)
	}
	status, body, _ = ana.postHX("/utilities/"+util.ID+"/repeat", url.Values{
		"_csrf": {csrf(t, utilitiesPage)},
	})
	if status != http.StatusOK || body != "" {
		t.Fatalf("repeat disable autosave %d %q", status, body)
	}
	utils, err = st.Utilities(ctx, homes[0].ID)
	if err != nil || len(utils) != 1 || utils[0].Repeats {
		t.Fatalf("repeat disable not saved: %+v %v", utils, err)
	}
	status, body, _ = ana.postHX("/utilities/"+util.ID+"/repeat", url.Values{
		"_csrf":   {csrf(t, utilitiesPage)},
		"repeats": {"1"},
	})
	if status != http.StatusOK || body != "" {
		t.Fatalf("repeat re-enable autosave %d %q", status, body)
	}
	ana.followPath("/")
	bills, err := st.Bills(ctx, homes[0].ID)
	if err != nil || len(bills) < 3 {
		t.Fatal(err, len(bills))
	}
	billCount := len(bills)
	var repeated *store.Bill
	for i := range bills {
		if bills[i].PeriodStart.Equal(start.AddDate(0, 2, 0)) {
			repeated = &bills[i]
		}
	}
	if repeated == nil {
		t.Fatalf("repeated bill %+v", repeated)
	}
	if repeated.PaidByParticipantID != "" || repeated.AmountCents != 10000 || len(repeated.Shares) != 1 || repeated.Shares[0].Paid {
		t.Fatalf("repeat fields %+v", repeated)
	}
	ana.followPath("/")
	bills, err = st.Bills(ctx, homes[0].ID)
	if err != nil || len(bills) != billCount {
		t.Fatal(err, len(bills))
	}
}

func TestDeleteBillOnRepeatingUtilityStaysDeleted(t *testing.T) {
	ts, st := newServer(t)
	ana := newBrowser(t, ts.URL)
	ana.register("Ana", "ana@example.com")
	_, page := ana.followPath("/")
	ana.submit("/households", url.Values{
		"_csrf":    {csrf(t, page)},
		"name":     {"Home"},
		"currency": {"USD"},
	}, "Household created.")

	ctx := context.Background()
	owner, err := st.UserByEmail(ctx, "ana@example.com")
	if err != nil {
		t.Fatal(err)
	}
	homes, err := st.ListHouseholds(ctx, owner.ID)
	if err != nil || len(homes) != 1 {
		t.Fatal(err, len(homes))
	}
	members, err := st.Members(ctx, homes[0].ID)
	if err != nil || len(members) != 1 {
		t.Fatal(err, len(members))
	}
	util, err := st.CreateUtility(ctx, homes[0].ID, "IPTU 706", "", "other")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetRepeats(ctx, homes[0].ID, util.ID, true); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	start := time.Date(now.Year(), now.Month()-2, 1, 0, 0, 0, 0, time.Local)
	end := start.AddDate(0, 1, -1)
	if _, err := st.CreateBill(ctx, store.NewBill{
		HouseholdID: homes[0].ID,
		UtilityID:   util.ID,
		PeriodStart: start,
		PeriodEnd:   end,
		DueDate:     end.AddDate(0, 0, 10),
		AmountCents: 72330,
		SplitMethod: "equal",
		CreatedBy:   owner.ID,
		Shares:      []store.NewShare{{ParticipantID: members[0].ParticipantID, AmountCents: 72330}},
	}); err != nil {
		t.Fatal(err)
	}

	ana.followPath("/bills")
	bills, err := st.Bills(ctx, homes[0].ID)
	if err != nil || len(bills) < 3 {
		t.Fatalf("expected at least 3 bills, got %d (%v)", len(bills), err)
	}
	beforeCount := len(bills)
	target := bills[0]
	for _, b := range bills {
		if b.PeriodStart.After(target.PeriodStart) {
			target = b
		}
	}

	_, billPage := ana.followPath("/bills/" + target.ID)
	wantForm := `<form method="post" action="/bills/` + target.ID + `/delete" hx-confirm="Delete this bill? This cannot be undone.">`
	if !strings.Contains(billPage, wantForm) {
		t.Fatalf("delete form missing hx-confirm on form element:\n%s", billPage)
	}

	ana.submit("/bills/"+target.ID+"/delete", url.Values{
		"_csrf": {csrf(t, billPage)},
	}, "Bill deleted.")

	afterBills, err := st.Bills(ctx, homes[0].ID)
	if err != nil || len(afterBills) != beforeCount-1 {
		t.Fatalf("expected %d bills after delete and redirect to /bills, got %d (%v)", beforeCount-1, len(afterBills), err)
	}
	ana.followPath("/")
	afterDashboard, err := st.Bills(ctx, homes[0].ID)
	if err != nil || len(afterDashboard) != beforeCount-1 {
		t.Fatalf("expected %d bills after visiting /, got %d (%v)", beforeCount-1, len(afterDashboard), err)
	}
}

func TestCancelAndRestoreBillFlow(t *testing.T) {
	ts, st := newServer(t)
	ana := newBrowser(t, ts.URL)
	ana.register("Ana", "ana@example.com")
	_, home := ana.followPath("/")
	ana.submit("/households", url.Values{
		"_csrf":    {csrf(t, home)},
		"name":     {"Home"},
		"currency": {"USD"},
	}, "Household created.")
	luis := newBrowser(t, ts.URL)
	luis.register("Luis", "luis@example.com")
	_, mpage := ana.followPath("/members")
	ana.submit("/members/invite", url.Values{"_csrf": {csrf(t, mpage)}, "email": {"luis@example.com"}}, "Invite created")
	inv := cookieValue(t, ana, "hearth_invite")
	_, ipage := luis.followPath("/invites/" + inv)
	luis.submit("/invites/"+inv+"/accept", url.Values{"_csrf": {csrf(t, ipage)}}, "joined the household")

	ctx := context.Background()
	owner, _ := st.UserByEmail(ctx, "ana@example.com")
	homes, _ := st.ListHouseholds(ctx, owner.ID)
	members, _ := st.Members(ctx, homes[0].ID)
	var anaPart, luisPart string
	for _, m := range members {
		if m.Name == "Ana" {
			anaPart = m.ParticipantID
		} else {
			luisPart = m.ParticipantID
		}
	}
	util, _ := st.CreateUtility(ctx, homes[0].ID, "Gas", "Gas Co", "gas")
	billID, err := st.CreateBill(ctx, store.NewBill{
		HouseholdID:         homes[0].ID,
		UtilityID:           util.ID,
		PeriodStart:         time.Date(2026, 10, 1, 0, 0, 0, 0, time.Local),
		PeriodEnd:           time.Date(2026, 10, 31, 0, 0, 0, 0, time.Local),
		DueDate:             time.Date(2026, 11, 10, 0, 0, 0, 0, time.Local),
		AmountCents:         10000,
		PaidByParticipantID: anaPart,
		SplitMethod:         "equal",
		CreatedBy:           owner.ID,
		Shares: []store.NewShare{
			{ParticipantID: anaPart, AmountCents: 5000},
			{ParticipantID: luisPart, AmountCents: 5000, Paid: true},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	_, billPage := ana.followPath("/bills/" + billID)
	if strings.Contains(billPage, "/delete") {
		t.Fatalf("paid bill should not offer delete:\n%s", billPage)
	}
	if !strings.Contains(billPage, "/cancel") {
		t.Fatalf("paid bill should offer cancel:\n%s", billPage)
	}
	ana.submit("/bills/"+billID+"/cancel", url.Values{"_csrf": {csrf(t, billPage)}}, "Bill marked as cancelled / reimbursed.")

	_, dash := ana.followPath("/")
	if strings.Contains(dash, "Luis owes Ana") {
		t.Fatalf("cancelled bill should not count toward balances:\n%s", dash)
	}
	status, _, _ := ana.get("/bills/" + billID + "/edit")
	if status != http.StatusUnprocessableEntity {
		t.Fatalf("editing cancelled bill got %d, want 422", status)
	}
	_, cancelledPage := ana.followPath("/bills/" + billID)
	ana.submit("/bills/"+billID+"/restore", url.Values{"_csrf": {csrf(t, cancelledPage)}}, "Bill restored.")
	_, restoredPage := ana.followPath("/bills/" + billID)
	if !strings.Contains(restoredPage, "Settled") {
		t.Fatalf("restored bill should be settled again:\n%s", restoredPage)
	}
}

func TestShareToggleRBAC(t *testing.T) {
	ts, st := newServer(t)
	ana := newBrowser(t, ts.URL)
	ana.register("Ana", "ana@example.com")
	_, home := ana.followPath("/")
	ana.submit("/households", url.Values{"_csrf": {csrf(t, home)}, "name": {"Home"}, "currency": {"USD"}}, "Household created.")
	luis := newBrowser(t, ts.URL)
	luis.register("Luis", "luis@example.com")
	_, mpage := ana.followPath("/members")
	ana.submit("/members/invite", url.Values{"_csrf": {csrf(t, mpage)}, "email": {"luis@example.com"}}, "Invite created")
	inv := cookieValue(t, ana, "hearth_invite")
	_, ipage := luis.followPath("/invites/" + inv)
	luis.submit("/invites/"+inv+"/accept", url.Values{"_csrf": {csrf(t, ipage)}}, "joined the household")

	ctx := context.Background()
	owner, _ := st.UserByEmail(ctx, "ana@example.com")
	homes, _ := st.ListHouseholds(ctx, owner.ID)
	kid, _ := st.AddParticipant(ctx, homes[0].ID, "Kid", "")
	members, _ := st.Members(ctx, homes[0].ID)
	var anaPart, luisPart string
	for _, m := range members {
		switch m.Name {
		case "Ana":
			anaPart = m.ParticipantID
		case "Luis":
			luisPart = m.ParticipantID
		}
	}
	util, _ := st.CreateUtility(ctx, homes[0].ID, "Water", "", "water")
	billID, _ := st.CreateBill(ctx, store.NewBill{
		HouseholdID:         homes[0].ID,
		UtilityID:           util.ID,
		PeriodStart:         time.Date(2026, 10, 1, 0, 0, 0, 0, time.Local),
		PeriodEnd:           time.Date(2026, 10, 31, 0, 0, 0, 0, time.Local),
		DueDate:             time.Date(2026, 11, 10, 0, 0, 0, 0, time.Local),
		AmountCents:         9000,
		PaidByParticipantID: anaPart,
		SplitMethod:         "equal",
		CreatedBy:           owner.ID,
		Shares: []store.NewShare{
			{ParticipantID: anaPart, AmountCents: 3000},
			{ParticipantID: luisPart, AmountCents: 3000},
			{ParticipantID: kid, AmountCents: 3000},
		},
	})
	_, luisPage := luis.followPath("/bills/" + billID)
	status, _, _ := luis.post("/bills/"+billID+"/paid", url.Values{
		"_csrf":          {csrf(t, luisPage)},
		"participant_id": {kid},
		"paid":           {"1"},
	})
	if status != http.StatusForbidden {
		t.Fatalf("non-owner non-payer toggling kid share got %d, want 403", status)
	}
	luis.submit("/bills/"+billID+"/paid", url.Values{
		"_csrf":          {csrf(t, luisPage)},
		"participant_id": {luisPart},
		"paid":           {"1"},
	}, "marked as paid")
}

func TestChangePasswordFlow(t *testing.T) {
	ts, _ := newServer(t)
	ana := newBrowser(t, ts.URL)
	ana.register("Ana", "ana@example.com")
	_, acct := ana.followPath("/account")
	status, body, _ := ana.post("/account/password", url.Values{
		"_csrf":            {csrf(t, acct)},
		"current_password": {"wrong-password"},
		"new_password":     {"new-secure-password"},
		"confirm_password": {"new-secure-password"},
	})
	if status != http.StatusUnprocessableEntity || !strings.Contains(body, "Current password is incorrect.") {
		t.Fatalf("wrong current password: %d %s", status, body)
	}
	ana.submit("/account/password", url.Values{
		"_csrf":            {csrf(t, acct)},
		"current_password": {"correct-horse"},
		"new_password":     {"new-secure-password"},
		"confirm_password": {"new-secure-password"},
	}, "Password updated.")
	ana.submit("/logout", url.Values{"_csrf": {csrf(t, acct)}}, "Log in")
	_, login := ana.followPath("/login")
	ana.submit("/oauth/authorize", url.Values{
		"_csrf":         {csrf(t, login)},
		"state":         {inputValue(t, login, "state")},
		"client_id":     {inputValue(t, login, "client_id")},
		"redirect_uri":  {inputValue(t, login, "redirect_uri")},
		"response_type": {"code"},
		"email":         {"ana@example.com"},
		"password":      {"new-secure-password"},
	}, "Start a household")
}

func TestEditBillWithDepartedParticipant(t *testing.T) {
	ts, st := newServer(t)
	ana := newBrowser(t, ts.URL)
	ana.register("Ana", "ana@example.com")
	_, home := ana.followPath("/")
	ana.submit("/households", url.Values{"_csrf": {csrf(t, home)}, "name": {"Home"}, "currency": {"USD"}}, "Household created.")
	ctx := context.Background()
	owner, _ := st.UserByEmail(ctx, "ana@example.com")
	homes, _ := st.ListHouseholds(ctx, owner.ID)
	kid, _ := st.AddParticipant(ctx, homes[0].ID, "Kid", "")
	members, _ := st.Members(ctx, homes[0].ID)
	anaPart := members[0].ParticipantID
	util, _ := st.CreateUtility(ctx, homes[0].ID, "Internet", "ISP", "internet")
	billID, _ := st.CreateBill(ctx, store.NewBill{
		HouseholdID:         homes[0].ID,
		UtilityID:           util.ID,
		PeriodStart:         time.Date(2026, 10, 1, 0, 0, 0, 0, time.Local),
		PeriodEnd:           time.Date(2026, 10, 31, 0, 0, 0, 0, time.Local),
		DueDate:             time.Date(2026, 11, 10, 0, 0, 0, 0, time.Local),
		AmountCents:         10000,
		PaidByParticipantID: kid,
		SplitMethod:         "equal",
		CreatedBy:           owner.ID,
		Shares: []store.NewShare{
			{ParticipantID: anaPart, AmountCents: 5000, Paid: true},
			{ParticipantID: kid, AmountCents: 5000},
		},
	})
	if err := st.RemoveParticipant(ctx, homes[0].ID, kid); err != nil {
		t.Fatal(err)
	}
	_, editPage := ana.followPath("/bills/" + billID + "/edit")
	if !strings.Contains(editPage, "Kid") || !strings.Contains(editPage, "removed") {
		t.Fatalf("expected removed participant on edit page:\n%s", editPage)
	}
	ana.submit("/bills/"+billID, url.Values{
		"_csrf":              {csrf(t, editPage)},
		"editing":            {"1"},
		"bill_id":            {billID},
		"utility_id":         {util.ID},
		"period_start":       {"2026-10-01"},
		"period_end":         {"2026-10-31"},
		"due_date":           {"2026-11-12"},
		"amount":             {"100.00"},
		"paid_by":            {kid},
		"split_method":       {"equal"},
		"includes_sent":      {"1"},
		"include_" + anaPart: {"1"},
		"include_" + kid:     {"1"},
		"notes":              {"updated note"},
	}, "Bill updated.")
}

func TestExportBillsCSV(t *testing.T) {
	ts, st := newServer(t)
	ana := newBrowser(t, ts.URL)
	ana.register("Ana", "ana@example.com")
	_, home := ana.followPath("/")
	ana.submit("/households", url.Values{"_csrf": {csrf(t, home)}, "name": {"Home"}, "currency": {"USD"}}, "Household created.")
	ctx := context.Background()
	owner, _ := st.UserByEmail(ctx, "ana@example.com")
	homes, _ := st.ListHouseholds(ctx, owner.ID)
	members, _ := st.Members(ctx, homes[0].ID)
	util, _ := st.CreateUtility(ctx, homes[0].ID, "=SUM(1,1)", "Co", "other")
	_, _ = st.CreateBill(ctx, store.NewBill{
		HouseholdID: homes[0].ID,
		UtilityID:   util.ID,
		PeriodStart: time.Date(2026, 10, 1, 0, 0, 0, 0, time.Local),
		PeriodEnd:   time.Date(2026, 10, 31, 0, 0, 0, 0, time.Local),
		DueDate:     time.Date(2026, 11, 10, 0, 0, 0, 0, time.Local),
		AmountCents: 12345,
		SplitMethod: "equal",
		CreatedBy:   owner.ID,
		Shares:      []store.NewShare{{ParticipantID: members[0].ParticipantID, AmountCents: 12345}},
	})
	status, body, header := ana.get("/bills/export.csv")
	if status != http.StatusOK {
		t.Fatalf("csv status %d", status)
	}
	if !strings.HasPrefix(header.Get("Content-Type"), "text/csv") {
		t.Fatalf("content type %q", header.Get("Content-Type"))
	}
	if !strings.Contains(body, "'=SUM(1,1)") || !strings.Contains(body, "123.45") {
		t.Fatalf("unexpected csv:\n%s", body)
	}
}

func TestConcurrentRefreshGrace(t *testing.T) {
	ts, _ := newServer(t)
	ana := newBrowser(t, ts.URL)
	ana.register("Ana", "ana@example.com")
	refresh := cookieValue(t, ana, "hearth_refresh")

	u, _ := url.Parse(ts.URL)
	var wg sync.WaitGroup
	codes := make([]int, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			jar, _ := cookiejar.New(nil)
			jar.SetCookies(u, []*http.Cookie{{Name: "hearth_refresh", Value: refresh, Path: "/"}})
			cl := &http.Client{Jar: jar, CheckRedirect: func(r *http.Request, via []*http.Request) error { return http.ErrUseLastResponse }}
			resp, err := cl.Get(ts.URL + "/")
			if err != nil {
				t.Error(err)
				return
			}
			_ = resp.Body.Close()
			codes[idx] = resp.StatusCode
		}(i)
	}
	wg.Wait()
	if codes[0] != http.StatusOK || codes[1] != http.StatusOK {
		t.Fatalf("expected both concurrent refreshes to succeed (200), got %v", codes)
	}
}

type browser struct {
	t      *testing.T
	base   string
	client *http.Client
}

func newServer(t *testing.T) (*httptest.Server, *store.Store) {
	t.Helper()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "hearth.db")
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	srv, err := web.New(config.Config{Env: "test", DataPath: dbPath}, st, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	return httptest.NewServer(srv.Routes()), st
}

func newBrowser(t *testing.T, base string) *browser {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	return &browser{
		t:    t,
		base: base,
		client: &http.Client{
			Jar:     jar,
			Timeout: 0,
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}
}

func (b *browser) register(name, email string) {
	b.t.Helper()
	status, body, _ := b.get("/register")
	if status != http.StatusOK {
		b.t.Fatalf("register page %d", status)
	}
	b.submit("/register", url.Values{
		"_csrf":         {csrf(b.t, body)},
		"state":         {inputValue(b.t, body, "state")},
		"client_id":     {inputValue(b.t, body, "client_id")},
		"redirect_uri":  {inputValue(b.t, body, "redirect_uri")},
		"response_type": {"code"},
		"name":          {name},
		"email":         {email},
		"password":      {"correct-horse"},
	}, "")
}

func (b *browser) submit(path string, form url.Values, want string) {
	b.t.Helper()
	if form.Get("_csrf") == "" {
		_, page, _ := b.get(path)
		form.Set("_csrf", csrf(b.t, page))
	}
	status, body, header := b.post(path, form)
	if status != http.StatusSeeOther && status != http.StatusFound {
		b.t.Fatalf("POST %s status %d\n%s", path, status, body)
	}
	_, landed := b.follow(header)
	if want != "" && !strings.Contains(landed, want) {
		b.t.Fatalf("POST %s landing missing %q\n%s", path, want, landed)
	}
}

func (b *browser) followPath(path string) (int, string) {
	b.t.Helper()
	status, body, _ := b.get(path)
	if status != http.StatusOK {
		b.t.Fatalf("GET %s status %d\n%s", path, status, body)
	}
	return status, body
}

func (b *browser) get(path string) (int, string, http.Header) {
	return b.send(http.MethodGet, path, nil)
}

func (b *browser) post(path string, form url.Values) (int, string, http.Header) {
	return b.send(http.MethodPost, path, form)
}

func (b *browser) postHX(path string, form url.Values) (int, string, http.Header) {
	return b.sendWithHeaders(http.MethodPost, path, form, http.Header{"HX-Request": []string{"true"}})
}

func (b *browser) send(method, path string, form url.Values) (int, string, http.Header) {
	return b.sendWithHeaders(method, path, form, nil)
}

func (b *browser) sendWithHeaders(method, path string, form url.Values, headers http.Header) (int, string, http.Header) {
	b.t.Helper()
	var reader io.Reader
	if form != nil {
		reader = strings.NewReader(form.Encode())
	}
	target := path
	if !strings.HasPrefix(path, "http") {
		target = b.base + path
	}
	req, err := http.NewRequest(method, target, reader)
	if err != nil {
		b.t.Fatal(err)
	}
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	for name, values := range headers {
		for _, value := range values {
			req.Header.Add(name, value)
		}
	}
	resp, err := b.client.Do(req)
	if err != nil {
		b.t.Fatal(err)
	}
	defer resp.Body.Close()
	payload, err := io.ReadAll(resp.Body)
	if err != nil {
		b.t.Fatal(err)
	}
	return resp.StatusCode, string(payload), resp.Header
}

func (b *browser) follow(header http.Header) (int, string) {
	b.t.Helper()
	loc := header.Get("Location")
	var status int
	var body string
	for i := 0; i < 6; i++ {
		if loc == "" {
			b.t.Fatal("missing redirect")
		}
		if strings.HasPrefix(loc, b.base) {
			loc = strings.TrimPrefix(loc, b.base)
		}
		var hdr http.Header
		status, body, hdr = b.get(loc)
		if status == http.StatusOK {
			return status, body
		}
		if status != http.StatusSeeOther && status != http.StatusFound {
			b.t.Fatalf("redirect %s status %d\n%s", loc, status, body)
		}
		loc = hdr.Get("Location")
	}
	b.t.Fatalf("too many redirects, last %d\n%s", status, body)
	return status, body
}

func inputValue(t *testing.T, body, name string) string {
	t.Helper()
	key := `name="` + name + `" value="`
	i := strings.Index(body, key)
	if i < 0 {
		t.Fatalf("input %s missing\n%s", name, body)
	}
	rest := body[i+len(key):]
	j := strings.Index(rest, `"`)
	if j < 0 {
		t.Fatal("input truncated")
	}
	return rest[:j]
}

func csrf(t *testing.T, body string) string {
	t.Helper()
	return inputValue(t, body, "_csrf")
}

func cookieValue(t *testing.T, b *browser, name string) string {
	t.Helper()
	u, err := url.Parse(b.base)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range b.client.Jar.Cookies(u) {
		if c.Name == name {
			return c.Value
		}
	}
	t.Fatalf("cookie %s missing", name)
	return ""
}
