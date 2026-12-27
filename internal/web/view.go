package web

import (
	"html/template"

	"hearth/internal/store"
)

type Shell struct {
	Title         string
	Body          template.HTML
	Active        string
	CSRF          string
	Notice        string
	Error         string
	Year          int
	AssetVersion  string
	UserName      string
	UserEmail     string
	UserInitials  string
	OpenBillCount int
	IsOwner       bool
	HasHousehold  bool
	HouseholdName string
	HouseholdID   string
	Currency      string
	Households    []HouseholdOption
}

type AuthView struct {
	Shell
	InviteHousehold string
	InviteEmail     string
	Token           string
	ClientID        string
	RedirectURI     string
	OAuthState      string
	LoggedIn        bool
	EmailMismatch   bool
	AlreadyMember   bool
	Name            string
	Email           string
}

type AccountView struct {
	Shell
}

type OnboardingView struct {
	Shell
	DraftName     string
	DraftCurrency string
	Currencies    []string
}

type DashboardView struct {
	Shell
	YouOwe         string
	YouOweCents    int64
	OwedToYou      string
	OwedToYouCents int64
	OweCount       int
	OwedCount      int
	AttentionCount int
	BalanceLines   []BalanceLine
	Attention      []BillRow
	ShowSetup      bool
	MemberCount    int
	HasUtilities   bool
	SettledUp      bool
	Chart          string
	ChartJSON      string
	Latest         []BillRow
	Recent         []BillRow
}

type BillMonthGroup struct {
	Label string
	Count int
	Total string
	Rows  []BillRow
}

type BillsView struct {
	Shell
	Filter      string
	BillRows    []BillRow
	MonthGroups []BillMonthGroup
}

type SplitFieldsView struct {
	People   []Person
	Form     BillForm
	Currency string
	Fields   map[string]string
	OOB      bool
}

type BillFormView struct {
	Shell
	Utilities []UtilityOption
	People    []Person
	Form      BillForm
	Fields    map[string]string
	OOB       bool
}

type BillShowView struct {
	Shell
	People []Person
	Bill   BillDetail
}

type UtilityEditView struct {
	Shell
	UtilityID        string
	Name             string
	Provider         string
	SelectedCategory string
	Categories       []Choice
}

type UtilitiesView struct {
	Shell
	Name             string
	Provider         string
	SelectedCategory string
	Categories       []Choice
	People           []Person
	UtilityRows      []UtilityRow
}

type MembersView struct {
	Shell
	MemberRows    []Person
	InviteRows    []InviteRow
	InviteURL     string
	DraftName     string
	DraftCurrency string
	Currencies    []string
}

type HouseholdOption struct {
	ID       string
	Name     string
	Selected bool
}

type Choice struct {
	Value string
	Label string
}

type BalanceLine struct {
	Text         string
	Amount       string
	FromInitials string
	Yours        bool
	Itemized     []ItemizedDebtLine
}

type ItemizedDebtLine struct {
	Text   string
	Amount string
}

type BillRow struct {
	ID          string
	Utility     string
	Category    string
	CategoryKey string
	Period      string
	Due         string
	DueClass    string
	Amount      string
	Status      string
	StatusLabel string
	Payer       string
	Yours       string
}

type Person struct {
	ID             string
	Name           string
	Initials       string
	Email          string
	Role           string
	Joined         string
	IsSelf         bool
	IsOwner        bool
	HasAccount     bool
	Inactive       bool
	Included       bool
	Contributed    string
	ContributedPct int
}

type UtilityOption struct {
	ID    string
	Label string
}

type UtilityRow struct {
	ID          string
	Name        string
	Provider    string
	Category    string
	CategoryKey string
	Repeats     bool
	People      []Person
}

type InviteRow struct {
	ID      string
	Email   string
	Expires string
}

type BillForm struct {
	BillID         string
	Editing        bool
	UtilityID      string
	PeriodStart    string
	PeriodEnd      string
	DueDate        string
	Amount         string
	PaidBy         string
	InvoiceRef     string
	Notes          string
	SplitMethod    string
	IncludesSent   bool
	AppliedUtility string
	Include        map[string]bool
	Paid           map[string]bool
	Weights        map[string]string
	Amounts        map[string]string
	Preview        []SharePreview
	PreviewError   string
}

type SharePreview struct {
	Name   string
	Amount string
}

type BillDetail struct {
	ID              string
	Utility         string
	Provider        string
	Category        string
	CategoryKey     string
	Period          string
	Due             string
	DueClass        string
	Amount          string
	Status          string
	StatusLabel     string
	Payer           string
	AwaitingPayer   bool
	InvoiceRef      string
	Notes           string
	SplitLabel      string
	Recorded        string
	Cancelled       bool
	CancelledOn     string
	CanDelete       bool
	CanCancel       bool
	CanRestore      bool
	ShowWeights     bool
	TotalShares     int
	SettledShares   int
	SettledPct      int
	RemainingAmount string
	Shares          []ShareRow
}

type ShareRow struct {
	UserID   string
	Name     string
	Initials string
	Amount   string
	Paid     string
	Left     string
	Weight   int
	Covered  bool
	Payable  bool
	CanClear bool
}

type scope struct {
	User       store.User
	Access     store.Access
	Household  store.Household
	Membership store.Membership
	Households []store.Household
	SelfID     string
}

func (sc scope) owner() bool {
	return sc.Membership.Role == "owner"
}
