// Package cluster is the pure logic of the shared-order splitter: the member
// roll, the master orders, the split of an order across members by capacity
// and skill, the tracking and quality check of each sub-order, and the
// consolidation and payout at the end. It does no I/O; the store and the HTTP
// layer sit outside it.
package cluster

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

// Market is where the cluster trades. It only changes labels and the
// identifier checks offered; the arithmetic is the same.
type Market string

const (
	India       Market = "IN"
	Philippines Market = "PH"
)

// Settings are the cluster's own choices. Every figure here is the owner's,
// not the law's.
type Settings struct {
	ClusterName string `json:"clusterName"`
	Market      Market `json:"market"`
	// TaxID is the cluster's own GSTIN (India) or TIN (Philippines). Optional.
	TaxID string `json:"taxId"`
	// Udyam is the cluster's Udyam registration number, if it has one.
	Udyam string `json:"udyam"`
	// BufferDays are held back before an order's due date for quality check,
	// packing and consolidation. Members are planned to finish by then.
	BufferDays int `json:"bufferDays"`
	// MemberTaxRate is the GST or VAT a tax-registered member charges on what
	// they supply to the cluster. It is the owner's figure: the right rate
	// depends on the product and changes, so check current rules.
	MemberTaxRate BasisPoints `json:"memberTaxRate"`
}

// DefaultBufferDays is this tool's own convention, not a rule.
const DefaultBufferDays = 7

// Skill is a craft a member can do, at a grade of 1 (can do it), 2 (good) or
// 3 (master). The grades are the cluster's own judgement.
type Skill struct {
	Name  string `json:"name"`
	Grade int    `json:"grade"`
}

// Member is one weaver, artisan or producer unit in the cluster.
type Member struct {
	ID       string  `json:"id"`
	Name     string  `json:"name"`
	Location string  `json:"location"`
	Skills   []Skill `json:"skills"`
	// WeeklyCapacity is how many pieces of a typical order this member turns
	// out in a week, by the cluster's own reckoning.
	WeeklyCapacity int  `json:"weeklyCapacity"`
	Active         bool `json:"active"`
	// TaxRegistered means the member invoices the cluster with GST or VAT on
	// top. An unregistered member's payout carries none.
	TaxRegistered bool   `json:"taxRegistered"`
	TaxID         string `json:"taxId"`
	Udyam         string `json:"udyam"`
	Notes         string `json:"notes"`
}

// Order is a master order from a buyer, too big for one member.
type Order struct {
	ID       string `json:"id"`
	Buyer    string `json:"buyer"`
	Product  string `json:"product"`
	Skill    string `json:"skill"`
	MinGrade int    `json:"minGrade"`
	Quantity int    `json:"quantity"`
	Currency string `json:"currency"`
	// UnitPrice is what the buyer pays the cluster per piece.
	UnitPrice Money `json:"unitPrice"`
	// Retention is the share of the buyer's price the cluster keeps for its
	// common costs, as set by its own bylaws or members' resolution.
	Retention BasisPoints `json:"retention"`
	// MemberRate, if set, overrides the rate derived from price and retention.
	MemberRate Money  `json:"memberRate"`
	Due        string `json:"due"`
	// MinLot is the smallest sub-order worth handing to a member: below it the
	// yarn, the warp and the trip are not worth it.
	MinLot     int    `json:"minLot"`
	Dispatched string `json:"dispatched"`
	Notes      string `json:"notes"`
}

// RateForMembers is the per-piece rate a member is paid on this order before
// any tax: the override if one is set, otherwise the buyer's price less the
// cluster's retention.
func (o Order) RateForMembers() Money {
	if o.MemberRate > 0 {
		return o.MemberRate
	}
	return ApplyRate(o.UnitPrice, 10000-o.Retention)
}

// Status of a sub-order. The flow is assigned → weaving → delivered → checked
// → paid, with cancelled possible from any state before paid.
type Status string

const (
	Assigned  Status = "assigned"
	Weaving   Status = "weaving"
	Delivered Status = "delivered"
	Checked   Status = "checked"
	Paid      Status = "paid"
	Cancelled Status = "cancelled"
)

var allStatuses = []Status{Assigned, Weaving, Delivered, Checked, Paid, Cancelled}

// Open is true while the member is still making pieces for this sub-order.
func (s Status) Open() bool { return s == Assigned || s == Weaving || s == Delivered }

// SubOrder is one member's share of an order.
type SubOrder struct {
	ID       string `json:"id"`
	OrderID  string `json:"orderId"`
	MemberID string `json:"memberId"`
	Quantity int    `json:"quantity"`
	Rate     Money  `json:"rate"`
	Status   Status `json:"status"`
	// Delivered counts every piece handed in, including ones later rejected
	// and reworked pieces handed in again.
	Delivered int    `json:"delivered"`
	Accepted  int    `json:"accepted"`
	Rejected  int    `json:"rejected"`
	QCNotes   string `json:"qcNotes"`
	Advance   Money  `json:"advance"`
	Assigned  string `json:"assignedOn"`
	PaidOn    string `json:"paidOn"`
}

// Yield is how many good pieces this sub-order is expected to contribute.
// While it is open that is its quantity; once checked, paid or cancelled it is
// what passed the quality check, because nothing more is coming from it.
func (s SubOrder) Yield() int {
	if s.Status.Open() {
		return s.Quantity
	}
	return s.Accepted
}

// Remaining is what the member still owes on an open sub-order.
func (s SubOrder) Remaining() int {
	if !s.Status.Open() {
		return 0
	}
	if s.Accepted >= s.Quantity {
		return 0
	}
	return s.Quantity - s.Accepted
}

// Register is everything the tool keeps.
type Register struct {
	Settings  Settings   `json:"settings"`
	Members   []Member   `json:"members"`
	Orders    []Order    `json:"orders"`
	SubOrders []SubOrder `json:"subOrders"`
}

// New starts an empty register with this tool's defaults.
func New() *Register {
	return &Register{Settings: Settings{Market: India, BufferDays: DefaultBufferDays}}
}

// Normalise fills defaults a hand-edited or older file may lack and keeps the
// lists in a stable order.
func (r *Register) Normalise() {
	if r.Settings.Market != Philippines {
		r.Settings.Market = India
	}
	if r.Settings.BufferDays < 0 {
		r.Settings.BufferDays = 0
	}
	if r.Members == nil {
		r.Members = []Member{}
	}
	if r.Orders == nil {
		r.Orders = []Order{}
	}
	if r.SubOrders == nil {
		r.SubOrders = []SubOrder{}
	}
	sort.SliceStable(r.Members, func(i, j int) bool { return r.Members[i].ID < r.Members[j].ID })
	sort.SliceStable(r.Orders, func(i, j int) bool { return r.Orders[i].ID < r.Orders[j].ID })
	sort.SliceStable(r.SubOrders, func(i, j int) bool { return r.SubOrders[i].ID < r.SubOrders[j].ID })
}

// ValidateSettings checks the owner's settings before they are saved.
func (s Settings) Validate() error {
	if s.Market != India && s.Market != Philippines {
		return fmt.Errorf("market %q is not IN or PH", s.Market)
	}
	if s.BufferDays < 0 || s.BufferDays > 180 {
		return errors.New("the buffer must be between 0 and 180 days")
	}
	if err := s.MemberTaxRate.Validate("the member tax rate"); err != nil {
		return err
	}
	return checkIdentifiers(s.Market, s.TaxID, s.Udyam)
}

// ---------- dates ----------

// ParseDate reads YYYY-MM-DD. An empty string is allowed and means "not set".
func ParseDate(raw string) (time.Time, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}, nil
	}
	t, err := time.Parse(time.DateOnly, raw)
	if err != nil {
		return time.Time{}, fmt.Errorf("%q is not a date in the form YYYY-MM-DD", raw)
	}
	return t, nil
}

// DaysBetween counts whole days from a to b (negative if b is earlier).
func DaysBetween(a, b time.Time) int {
	return int(b.Sub(a).Hours() / 24)
}

// ---------- members ----------

func cleanSkill(name string) string { return strings.ToLower(strings.TrimSpace(name)) }

// PutMember adds a member or replaces the one with the same ID. A member
// without an ID gets the next free one.
func (r *Register) PutMember(m Member) (Member, error) {
	m.Name = strings.TrimSpace(m.Name)
	if m.Name == "" {
		return Member{}, errors.New("a member needs a name")
	}
	if m.WeeklyCapacity < 0 || m.WeeklyCapacity > 100000 {
		return Member{}, errors.New("weekly capacity must be between 0 and 100000 pieces")
	}
	seen := map[string]bool{}
	skills := []Skill{}
	for _, s := range m.Skills {
		s.Name = cleanSkill(s.Name)
		if s.Name == "" {
			continue
		}
		if seen[s.Name] {
			return Member{}, fmt.Errorf("skill %q is listed twice", s.Name)
		}
		if s.Grade < 1 || s.Grade > 3 {
			return Member{}, fmt.Errorf("skill %q needs a grade of 1, 2 or 3", s.Name)
		}
		seen[s.Name] = true
		skills = append(skills, s)
	}
	sort.Slice(skills, func(i, j int) bool { return skills[i].Name < skills[j].Name })
	m.Skills = skills
	m.TaxID = strings.ToUpper(strings.TrimSpace(m.TaxID))
	m.Udyam = strings.ToUpper(strings.TrimSpace(m.Udyam))
	if err := checkIdentifiers(r.Settings.Market, m.TaxID, m.Udyam); err != nil {
		return Member{}, fmt.Errorf("%s: %w", m.Name, err)
	}
	if m.ID == "" {
		m.ID = nextID("M", len(r.Members), func(id string) bool { _, ok := r.Member(id); return ok })
		r.Members = append(r.Members, m)
		return m, nil
	}
	for i := range r.Members {
		if r.Members[i].ID == m.ID {
			r.Members[i] = m
			return m, nil
		}
	}
	r.Members = append(r.Members, m)
	r.Normalise()
	return m, nil
}

// Member finds a member by ID.
func (r *Register) Member(id string) (Member, bool) {
	for _, m := range r.Members {
		if m.ID == id {
			return m, true
		}
	}
	return Member{}, false
}

// RemoveMember deletes a member who has never been given work. One with any
// sub-order on record is kept, because the payout history names them; mark
// them inactive instead.
func (r *Register) RemoveMember(id string) error {
	for _, s := range r.SubOrders {
		if s.MemberID == id {
			return errors.New("this member has sub-orders on record; mark them inactive instead of deleting")
		}
	}
	for i, m := range r.Members {
		if m.ID == id {
			r.Members = append(r.Members[:i], r.Members[i+1:]...)
			return nil
		}
	}
	return fmt.Errorf("no member %q", id)
}

// SkillGrade is the member's grade at a skill, or 0 if they lack it.
func (m Member) SkillGrade(skill string) int {
	skill = cleanSkill(skill)
	for _, s := range m.Skills {
		if s.Name == skill {
			return s.Grade
		}
	}
	return 0
}

// ---------- orders ----------

// PutOrder adds or replaces a master order.
func (r *Register) PutOrder(o Order) (Order, error) {
	o.Buyer = strings.TrimSpace(o.Buyer)
	o.Product = strings.TrimSpace(o.Product)
	o.Skill = cleanSkill(o.Skill)
	o.Currency = strings.ToUpper(strings.TrimSpace(o.Currency))
	if o.Product == "" {
		return Order{}, errors.New("an order needs a product")
	}
	if o.Skill == "" {
		return Order{}, errors.New("an order needs the skill it calls for, e.g. ikat or jamdani")
	}
	if o.Quantity < 1 || o.Quantity > 10_000_000 {
		return Order{}, errors.New("quantity must be at least one piece")
	}
	if o.MinGrade < 0 || o.MinGrade > 3 {
		return Order{}, errors.New("the minimum grade must be 0 to 3")
	}
	if o.MinGrade == 0 {
		o.MinGrade = 1
	}
	if o.MinLot < 0 || o.MinLot > o.Quantity {
		return Order{}, errors.New("the minimum lot must be between 0 and the order quantity")
	}
	if o.Currency == "" {
		o.Currency = r.defaultCurrency()
	}
	if o.Currency != "INR" && o.Currency != "PHP" {
		return Order{}, fmt.Errorf("currency %q is not INR or PHP", o.Currency)
	}
	if o.UnitPrice < 0 || o.MemberRate < 0 || o.UnitPrice > maxMoney/10_000_000 || o.MemberRate > maxMoney/10_000_000 {
		return Order{}, errors.New("prices must be positive and within range")
	}
	if err := o.Retention.Validate("the cluster retention"); err != nil {
		return Order{}, err
	}
	due, err := ParseDate(o.Due)
	if err != nil {
		return Order{}, err
	}
	if due.IsZero() {
		return Order{}, errors.New("an order needs a due date")
	}
	if _, err := ParseDate(o.Dispatched); err != nil {
		return Order{}, err
	}
	if o.ID == "" {
		o.ID = nextID("O", len(r.Orders), func(id string) bool { _, ok := r.Order(id); return ok })
		r.Orders = append(r.Orders, o)
		return o, nil
	}
	for i := range r.Orders {
		if r.Orders[i].ID == o.ID {
			if o.Quantity < r.acceptedOn(o.ID) {
				return Order{}, errors.New("the quantity cannot drop below pieces already accepted")
			}
			r.Orders[i] = o
			return o, nil
		}
	}
	r.Orders = append(r.Orders, o)
	r.Normalise()
	return o, nil
}

func (r *Register) defaultCurrency() string {
	if r.Settings.Market == Philippines {
		return "PHP"
	}
	return "INR"
}

// Order finds an order by ID.
func (r *Register) Order(id string) (Order, bool) {
	for _, o := range r.Orders {
		if o.ID == id {
			return o, true
		}
	}
	return Order{}, false
}

// RemoveOrder deletes an order and its sub-orders, unless any member has been
// paid on it — then it stays as the record of that payment.
func (r *Register) RemoveOrder(id string) error {
	if _, ok := r.Order(id); !ok {
		return fmt.Errorf("no order %q", id)
	}
	kept := r.SubOrders[:0:0]
	for _, s := range r.SubOrders {
		if s.OrderID == id && s.Status == Paid {
			return errors.New("members have been paid on this order; it stays as the record of those payments")
		}
		if s.OrderID != id {
			kept = append(kept, s)
		}
	}
	r.SubOrders = kept
	for i, o := range r.Orders {
		if o.ID == id {
			r.Orders = append(r.Orders[:i], r.Orders[i+1:]...)
			break
		}
	}
	return nil
}

// SubOrdersOf lists an order's sub-orders.
func (r *Register) SubOrdersOf(orderID string) []SubOrder {
	out := []SubOrder{}
	for _, s := range r.SubOrders {
		if s.OrderID == orderID {
			out = append(out, s)
		}
	}
	return out
}

// allocated is the expected good yield already placed for an order.
func (r *Register) allocated(orderID string) int {
	total := 0
	for _, s := range r.SubOrdersOf(orderID) {
		total += s.Yield()
	}
	return total
}

func (r *Register) acceptedOn(orderID string) int {
	total := 0
	for _, s := range r.SubOrdersOf(orderID) {
		total += s.Accepted
	}
	return total
}

// Unallocated is how many pieces of an order no member is yet expected to
// deliver: the whole order before the first split, and afterwards whatever
// rejections and cancellations have opened up.
func (r *Register) Unallocated(orderID string) int {
	o, ok := r.Order(orderID)
	if !ok {
		return 0
	}
	if gap := o.Quantity - r.allocated(orderID); gap > 0 {
		return gap
	}
	return 0
}

// ---------- sub-orders ----------

// UpdateSubOrder records progress on a sub-order: status, pieces delivered,
// the quality-check result, an advance, a changed quantity. The order, the
// member and the rate are fixed once assigned; cancel and re-split to move
// work to someone else.
func (r *Register) UpdateSubOrder(in SubOrder) (SubOrder, error) {
	idx := -1
	for i := range r.SubOrders {
		if r.SubOrders[i].ID == in.ID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return SubOrder{}, fmt.Errorf("no sub-order %q", in.ID)
	}
	cur := r.SubOrders[idx]
	if cur.Status == Paid && in.Status != Paid {
		return SubOrder{}, errors.New("this sub-order is paid and is now a record; it cannot be reopened")
	}
	if !validStatus(in.Status) {
		return SubOrder{}, fmt.Errorf("status %q is not one of assigned, weaving, delivered, checked, paid, cancelled", in.Status)
	}
	if in.Quantity < 1 {
		return SubOrder{}, errors.New("a sub-order needs at least one piece; cancel it instead")
	}
	if in.Delivered < 0 || in.Accepted < 0 || in.Rejected < 0 {
		return SubOrder{}, errors.New("piece counts cannot be negative")
	}
	if in.Accepted+in.Rejected > in.Delivered {
		return SubOrder{}, fmt.Errorf("%d accepted and %d rejected is more than the %d delivered", in.Accepted, in.Rejected, in.Delivered)
	}
	if in.Accepted > in.Quantity {
		return SubOrder{}, fmt.Errorf("%d accepted is more than the %d pieces this member was given", in.Accepted, in.Quantity)
	}
	if in.Advance < 0 {
		return SubOrder{}, errors.New("an advance cannot be negative")
	}
	if (in.Status == Checked || in.Status == Paid) && in.Delivered == 0 {
		return SubOrder{}, errors.New("nothing has been delivered to check")
	}
	if in.Status == Paid {
		if _, err := ParseDate(in.PaidOn); err != nil {
			return SubOrder{}, err
		}
		if in.PaidOn == "" {
			in.PaidOn = time.Now().Format(time.DateOnly)
		}
	} else {
		in.PaidOn = ""
	}
	if cur.Status == Paid {
		// A paid record only takes notes.
		cur.QCNotes = in.QCNotes
		r.SubOrders[idx] = cur
		return cur, nil
	}
	cur.Quantity, cur.Status = in.Quantity, in.Status
	cur.Delivered, cur.Accepted, cur.Rejected = in.Delivered, in.Accepted, in.Rejected
	cur.QCNotes, cur.Advance, cur.PaidOn = strings.TrimSpace(in.QCNotes), in.Advance, in.PaidOn
	r.SubOrders[idx] = cur
	return cur, nil
}

func validStatus(s Status) bool {
	for _, v := range allStatuses {
		if v == s {
			return true
		}
	}
	return false
}

// nextID returns prefix-NNN, the first free number after count.
func nextID(prefix string, count int, taken func(string) bool) string {
	for n := count + 1; ; n++ {
		id := fmt.Sprintf("%s-%03d", prefix, n)
		if !taken(id) {
			return id
		}
	}
}
