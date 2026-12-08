package cluster

import (
	"errors"
	"fmt"
	"sort"
	"time"
)

// Mode is how a split spreads the work.
type Mode string

const (
	// Proportional gives every eligible member a share in proportion to the
	// capacity they have free before the finish-by date. It spreads income
	// across the cluster and finishes soonest.
	Proportional Mode = "proportional"
	// Fewest fills the members with the most free capacity first, so the
	// order goes to as few looms as possible: less yarn to distribute, fewer
	// lots to check, more uniform cloth.
	Fewest Mode = "fewest"
)

// ParseMode reads a mode, defaulting to proportional.
func ParseMode(raw string) (Mode, error) {
	switch Mode(raw) {
	case "", Proportional:
		return Proportional, nil
	case Fewest:
		return Fewest, nil
	}
	return "", fmt.Errorf("mode %q is not proportional or fewest", raw)
}

// PlanLine is one member's place in a split: what they can take and what they
// are given, or why they were left out.
type PlanLine struct {
	MemberID       string `json:"memberId"`
	Name           string `json:"name"`
	Grade          int    `json:"grade"`
	WeeklyCapacity int    `json:"weeklyCapacity"`
	// Capacity is pieces they can make between now and the finish-by date.
	Capacity int `json:"capacity"`
	// Load is pieces still owed on their open sub-orders, on any order.
	Load      int    `json:"load"`
	Available int    `json:"available"`
	Quantity  int    `json:"quantity"`
	Amount    Money  `json:"amount"`
	Reason    string `json:"reason,omitempty"`
}

// Plan is a proposed split of an order's unallocated pieces.
type Plan struct {
	OrderID    string     `json:"orderId"`
	Mode       Mode       `json:"mode"`
	AsOf       string     `json:"asOf"`
	FinishBy   string     `json:"finishBy"`
	Days       int        `json:"days"`
	ToAllocate int        `json:"toAllocate"`
	Allocated  int        `json:"allocated"`
	Shortfall  int        `json:"shortfall"`
	Rate       Money      `json:"rate"`
	Total      Money      `json:"total"`
	Lines      []PlanLine `json:"lines"`
	Excluded   []PlanLine `json:"excluded"`
	Warnings   []string   `json:"warnings"`
}

// memberLoad is the pieces a member still owes across every open sub-order.
func (r *Register) memberLoad(memberID string) int {
	load := 0
	for _, s := range r.SubOrders {
		if s.MemberID == memberID {
			load += s.Remaining()
		}
	}
	return load
}

// PlanSplit proposes how to spread an order's unallocated pieces across the
// members who have the skill, at the order's minimum grade, and the free
// capacity to make them before the finish-by date (the due date less the
// cluster's buffer for quality check and packing). It changes nothing.
func (r *Register) PlanSplit(orderID string, asOf time.Time, mode Mode) (Plan, error) {
	o, ok := r.Order(orderID)
	if !ok {
		return Plan{}, fmt.Errorf("no order %q", orderID)
	}
	due, _ := ParseDate(o.Due)
	finishBy := due.AddDate(0, 0, -r.Settings.BufferDays)
	days := DaysBetween(asOf, finishBy)
	if days < 0 {
		days = 0
	}
	plan := Plan{
		OrderID: o.ID, Mode: mode, AsOf: asOf.Format(time.DateOnly), FinishBy: finishBy.Format(time.DateOnly),
		Days: days, ToAllocate: r.Unallocated(o.ID), Rate: o.RateForMembers(),
		Lines: []PlanLine{}, Excluded: []PlanLine{}, Warnings: []string{},
	}
	if plan.ToAllocate == 0 {
		plan.Warnings = append(plan.Warnings, "every piece of this order is already placed with a member")
		return plan, nil
	}
	if days == 0 {
		plan.Warnings = append(plan.Warnings, fmt.Sprintf("the finish-by date %s (due date less a %d-day buffer) has passed; no member has time left", plan.FinishBy, r.Settings.BufferDays))
	}

	var pool []PlanLine
	for _, m := range r.Members {
		line := PlanLine{MemberID: m.ID, Name: m.Name, Grade: m.SkillGrade(o.Skill), WeeklyCapacity: m.WeeklyCapacity}
		// shortcut: all open work is assumed to come before this order in each
		// member's queue; per-order scheduling would need due-date ordering.
		line.Load = r.memberLoad(m.ID)
		line.Capacity = m.WeeklyCapacity * days / 7
		if line.Capacity > line.Load {
			line.Available = line.Capacity - line.Load
		}
		switch {
		case !m.Active:
			line.Reason = "inactive"
		case line.Grade == 0:
			line.Reason = "does not have the skill " + o.Skill
		case line.Grade < o.MinGrade:
			line.Reason = fmt.Sprintf("grade %d is below the order's minimum of %d", line.Grade, o.MinGrade)
		case m.WeeklyCapacity == 0:
			line.Reason = "no weekly capacity recorded"
		case line.Available == 0:
			line.Reason = "no free capacity before the finish-by date"
		}
		if line.Reason != "" {
			plan.Excluded = append(plan.Excluded, line)
			continue
		}
		pool = append(pool, line)
	}

	// Stable order for every tie: more free capacity, then higher grade, then ID.
	sort.SliceStable(pool, func(i, j int) bool {
		if pool[i].Available != pool[j].Available {
			return pool[i].Available > pool[j].Available
		}
		if pool[i].Grade != pool[j].Grade {
			return pool[i].Grade > pool[j].Grade
		}
		return pool[i].MemberID < pool[j].MemberID
	})

	if mode == Fewest {
		pool = fillFewest(pool, plan.ToAllocate)
	} else {
		for {
			shares(pool, plan.ToAllocate)
			drop := belowMinLot(pool, o.MinLot)
			if drop < 0 {
				break
			}
			pool[drop].Reason = fmt.Sprintf("share of %d would be below the minimum lot of %d", pool[drop].Quantity, o.MinLot)
			pool[drop].Quantity = 0
			plan.Excluded = append(plan.Excluded, pool[drop])
			pool = append(pool[:drop], pool[drop+1:]...)
		}
	}

	for _, line := range pool {
		if line.Quantity == 0 {
			line.Reason = "not needed"
			plan.Excluded = append(plan.Excluded, line)
			continue
		}
		line.Amount = plan.Rate.Times(line.Quantity)
		plan.Allocated += line.Quantity
		plan.Total += line.Amount
		plan.Lines = append(plan.Lines, line)
	}
	plan.Shortfall = plan.ToAllocate - plan.Allocated
	if plan.Shortfall > 0 {
		plan.Warnings = append(plan.Warnings, fmt.Sprintf("%d pieces have no member with the skill and the time to make them; extend the due date, lower the minimum grade or minimum lot, or bring in another member", plan.Shortfall))
	}
	if mode == Fewest && o.MinLot > 0 && len(plan.Lines) > 0 && plan.Lines[len(plan.Lines)-1].Quantity < o.MinLot {
		plan.Warnings = append(plan.Warnings, fmt.Sprintf("the last lot is below the minimum lot of %d; adjust it by hand or use the proportional split", o.MinLot))
	}
	return plan, nil
}

// shares sets each line's quantity in proportion to its free capacity, using
// largest remainders so the shares add up exactly. If the pool cannot cover
// the order, everyone gets all they have free.
func shares(pool []PlanLine, want int) {
	total := 0
	for _, l := range pool {
		total += l.Available
	}
	if total <= want {
		for i := range pool {
			pool[i].Quantity = pool[i].Available
		}
		return
	}
	type rem struct{ idx, frac int }
	rems := make([]rem, len(pool))
	given := 0
	for i := range pool {
		exact := want * pool[i].Available
		pool[i].Quantity = exact / total
		given += pool[i].Quantity
		rems[i] = rem{i, exact % total}
	}
	// pool is already in tie-break order, so a stable sort keeps it for equal remainders.
	sort.SliceStable(rems, func(a, b int) bool { return rems[a].frac > rems[b].frac })
	for k := 0; given < want; k++ {
		pool[rems[k].idx].Quantity++
		given++
	}
}

// belowMinLot picks the line to drop when a share falls under the minimum
// lot: the one with the least free capacity among those under it, last in
// tie-break order. -1 when every share is large enough.
func belowMinLot(pool []PlanLine, minLot int) int {
	drop := -1
	for i, l := range pool {
		if l.Quantity < minLot {
			drop = i // pool is sorted by capacity descending, so the last hit is smallest
		}
	}
	if drop >= 0 && len(pool) == 1 {
		// One member left: give them what they can rather than nothing.
		return -1
	}
	return drop
}

func fillFewest(pool []PlanLine, want int) []PlanLine {
	for i := range pool {
		take := pool[i].Available
		if take > want {
			take = want
		}
		pool[i].Quantity = take
		want -= take
	}
	return pool
}

// Allocation is one member's lot when a split is committed, either straight
// from a plan or as adjusted by the coordinator.
type Allocation struct {
	MemberID string `json:"memberId"`
	Quantity int    `json:"quantity"`
}

// CommitSplit creates a sub-order per allocation. The coordinator may have
// changed the plan's numbers, so the hard rules are checked again here: the
// member must be active and have the skill at the order's grade, and the lots
// together cannot exceed what is unallocated. Capacity is a planning figure,
// not a hard rule: the coordinator may know a member can take more.
func (r *Register) CommitSplit(orderID string, lots []Allocation, assignedOn time.Time) ([]SubOrder, error) {
	o, ok := r.Order(orderID)
	if !ok {
		return nil, fmt.Errorf("no order %q", orderID)
	}
	if len(lots) == 0 {
		return nil, errors.New("there are no lots to assign")
	}
	sum := 0
	seen := map[string]bool{}
	for _, lot := range lots {
		m, ok := r.Member(lot.MemberID)
		if !ok {
			return nil, fmt.Errorf("no member %q", lot.MemberID)
		}
		if seen[lot.MemberID] {
			return nil, fmt.Errorf("%s appears twice in the split", m.Name)
		}
		seen[lot.MemberID] = true
		if lot.Quantity < 1 {
			return nil, fmt.Errorf("%s's lot must be at least one piece", m.Name)
		}
		if !m.Active {
			return nil, fmt.Errorf("%s is inactive", m.Name)
		}
		if g := m.SkillGrade(o.Skill); g < o.MinGrade {
			return nil, fmt.Errorf("%s does not have %s at grade %d or above", m.Name, o.Skill, o.MinGrade)
		}
		sum += lot.Quantity
	}
	if free := r.Unallocated(orderID); sum > free {
		return nil, fmt.Errorf("the lots add up to %d pieces but only %d are unallocated", sum, free)
	}
	n := len(r.SubOrdersOf(orderID))
	created := make([]SubOrder, 0, len(lots))
	for _, lot := range lots {
		n++
		s := SubOrder{
			ID: fmt.Sprintf("%s-%02d", o.ID, n), OrderID: o.ID, MemberID: lot.MemberID,
			Quantity: lot.Quantity, Rate: o.RateForMembers(), Status: Assigned,
			Assigned: assignedOn.Format(time.DateOnly),
		}
		r.SubOrders = append(r.SubOrders, s)
		created = append(created, s)
	}
	r.Normalise()
	return created, nil
}
