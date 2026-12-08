package cluster

import (
	"fmt"
	"time"
)

// TrackLine is one sub-order as the consolidation view sees it.
type TrackLine struct {
	SubOrder
	MemberName string `json:"memberName"`
	Remaining  int    `json:"remaining"`
	// Late is true when the sub-order is still open past the finish-by date.
	Late bool `json:"late"`
}

// Consolidation is where an order stands: how much is placed, made, passed
// and still owed, and whether it can ship.
type Consolidation struct {
	OrderID     string `json:"orderId"`
	Ordered     int    `json:"ordered"`
	Placed      int    `json:"placed"`
	Unallocated int    `json:"unallocated"`
	Delivered   int    `json:"delivered"`
	Accepted    int    `json:"accepted"`
	Rejected    int    `json:"rejected"`
	Outstanding int    `json:"outstanding"`
	// PassRate is accepted ÷ (accepted + rejected), in basis points.
	PassRate     BasisPoints `json:"passRate"`
	Dispatchable int         `json:"dispatchable"`
	Excess       int         `json:"excess"`
	FinishBy     string      `json:"finishBy"`
	// State is ready, short (nothing more is coming and it is not enough),
	// or in-progress.
	State string      `json:"state"`
	Lines []TrackLine `json:"lines"`
}

// Consolidate gathers an order's sub-orders into one view as of a date.
func (r *Register) Consolidate(orderID string, asOf time.Time) (Consolidation, error) {
	o, ok := r.Order(orderID)
	if !ok {
		return Consolidation{}, fmt.Errorf("no order %q", orderID)
	}
	due, _ := ParseDate(o.Due)
	finishBy := due.AddDate(0, 0, -r.Settings.BufferDays)
	c := Consolidation{OrderID: o.ID, Ordered: o.Quantity, Unallocated: r.Unallocated(o.ID),
		FinishBy: finishBy.Format(time.DateOnly), Lines: []TrackLine{}}
	for _, s := range r.SubOrdersOf(o.ID) {
		line := TrackLine{SubOrder: s, Remaining: s.Remaining()}
		if m, ok := r.Member(s.MemberID); ok {
			line.MemberName = m.Name
		}
		line.Late = s.Status.Open() && line.Remaining > 0 && asOf.After(finishBy)
		c.Placed += s.Yield()
		c.Delivered += s.Delivered
		c.Accepted += s.Accepted
		c.Rejected += s.Rejected
		c.Outstanding += line.Remaining
		c.Lines = append(c.Lines, line)
	}
	if checked := c.Accepted + c.Rejected; checked > 0 {
		c.PassRate = BasisPoints(int64(c.Accepted) * 10000 / int64(checked))
	}
	c.Dispatchable = min(c.Accepted, c.Ordered)
	c.Excess = max(c.Accepted-c.Ordered, 0)
	switch {
	case c.Accepted >= c.Ordered:
		c.State = "ready"
	case c.Outstanding == 0:
		c.State = "short"
	default:
		c.State = "in-progress"
	}
	return c, nil
}

// PayLine is what one member is owed on one sub-order.
type PayLine struct {
	SubOrderID    string `json:"subOrderId"`
	MemberID      string `json:"memberId"`
	MemberName    string `json:"memberName"`
	TaxID         string `json:"taxId"`
	TaxRegistered bool   `json:"taxRegistered"`
	Accepted      int    `json:"accepted"`
	Rate          Money  `json:"rate"`
	Gross         Money  `json:"gross"`
	Tax           Money  `json:"tax"`
	Advance       Money  `json:"advance"`
	// Payable is gross plus tax less the advance. Negative means the advance
	// was more than the work accepted and the member owes the difference.
	Payable Money  `json:"payable"`
	Status  Status `json:"status"`
	PaidOn  string `json:"paidOn"`
}

// Payout is the money side of an order once the cloth is in.
type Payout struct {
	OrderID  string      `json:"orderId"`
	Currency string      `json:"currency"`
	TaxRate  BasisPoints `json:"taxRate"`
	Lines    []PayLine   `json:"lines"`
	Gross    Money       `json:"gross"`
	Tax      Money       `json:"tax"`
	Advances Money       `json:"advances"`
	Payable  Money       `json:"payable"`
	// AlreadyPaid is the payable on lines marked paid; StillDue is the rest.
	AlreadyPaid Money `json:"alreadyPaid"`
	StillDue    Money `json:"stillDue"`
	// Revenue is the buyer's price on the pieces that can be dispatched.
	Revenue Money `json:"revenue"`
	// Retained is revenue less what members are paid before tax: the
	// cluster's share for its common costs. Member tax is a pass-through the
	// cluster may be able to set off, so it is left out of this figure.
	Retained Money    `json:"retained"`
	Notes    []string `json:"notes"`
}

// ComputePayout works out each member's payout on an order: accepted pieces
// at the sub-order's rate, plus GST or VAT at the cluster's rate if the member
// is tax-registered, less any advance.
func (r *Register) ComputePayout(orderID string) (Payout, error) {
	o, ok := r.Order(orderID)
	if !ok {
		return Payout{}, fmt.Errorf("no order %q", orderID)
	}
	p := Payout{OrderID: o.ID, Currency: o.Currency, TaxRate: r.Settings.MemberTaxRate, Lines: []PayLine{}, Notes: []string{}}
	accepted := 0
	for _, s := range r.SubOrdersOf(o.ID) {
		accepted += s.Accepted
		if s.Accepted == 0 && s.Advance == 0 {
			continue
		}
		m, _ := r.Member(s.MemberID)
		line := PayLine{SubOrderID: s.ID, MemberID: s.MemberID, MemberName: m.Name, TaxID: m.TaxID,
			TaxRegistered: m.TaxRegistered, Accepted: s.Accepted, Rate: s.Rate, Advance: s.Advance,
			Status: s.Status, PaidOn: s.PaidOn}
		line.Gross = s.Rate.Times(s.Accepted)
		if m.TaxRegistered {
			line.Tax = ApplyRate(line.Gross, r.Settings.MemberTaxRate)
		}
		line.Payable = line.Gross + line.Tax - line.Advance
		if line.Payable < 0 {
			p.Notes = append(p.Notes, fmt.Sprintf("%s was advanced %s more than the work accepted so far", m.Name, (-line.Payable).String()))
		}
		p.Gross += line.Gross
		p.Tax += line.Tax
		p.Advances += line.Advance
		p.Payable += line.Payable
		if s.Status == Paid {
			p.AlreadyPaid += line.Payable
		} else {
			p.StillDue += line.Payable
		}
		p.Lines = append(p.Lines, line)
	}
	p.Revenue = o.UnitPrice.Times(min(accepted, o.Quantity))
	p.Retained = p.Revenue - p.Gross
	if accepted > o.Quantity {
		p.Notes = append(p.Notes, fmt.Sprintf("%d accepted pieces are beyond the order quantity; members are paid for them but the buyer is not billed", accepted-o.Quantity))
	}
	if p.Tax > 0 && r.Settings.MemberTaxRate > 0 {
		p.Notes = append(p.Notes, fmt.Sprintf("tax at %s%% on registered members' supplies is your own setting; check the current rate for this product", r.Settings.MemberTaxRate.Percent()))
	}
	return p, nil
}

// MemberStats is a member's record across every order.
type MemberStats struct {
	MemberID  string      `json:"memberId"`
	Open      int         `json:"open"`
	Load      int         `json:"load"`
	Delivered int         `json:"delivered"`
	Accepted  int         `json:"accepted"`
	Rejected  int         `json:"rejected"`
	PassRate  BasisPoints `json:"passRate"`
	// Earned is the gross on accepted pieces, by currency, before tax.
	Earned map[string]Money `json:"earned"`
}

// Stats summarises every member's work, for the member roll.
func (r *Register) Stats() []MemberStats {
	out := make([]MemberStats, 0, len(r.Members))
	for _, m := range r.Members {
		st := MemberStats{MemberID: m.ID, Earned: map[string]Money{}}
		for _, s := range r.SubOrders {
			if s.MemberID != m.ID {
				continue
			}
			if s.Status.Open() {
				st.Open++
			}
			st.Load += s.Remaining()
			st.Delivered += s.Delivered
			st.Accepted += s.Accepted
			st.Rejected += s.Rejected
			if o, ok := r.Order(s.OrderID); ok && s.Accepted > 0 {
				st.Earned[o.Currency] += s.Rate.Times(s.Accepted)
			}
		}
		if checked := st.Accepted + st.Rejected; checked > 0 {
			st.PassRate = BasisPoints(int64(st.Accepted) * 10000 / int64(checked))
		}
		out = append(out, st)
	}
	return out
}
