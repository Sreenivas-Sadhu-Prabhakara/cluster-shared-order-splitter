package cluster

import (
	"strings"
	"testing"
	"time"
)

var day0 = time.Date(2027, time.January, 4, 0, 0, 0, 0, time.UTC)

// fixture: three ikat weavers and one jamdani weaver, an order of 100 ikat
// sarees due 42 days out, a 7-day buffer: 35 days = 5 weeks to weave.
func fixture(t *testing.T) *Register {
	t.Helper()
	r := New()
	for _, m := range []Member{
		{Name: "Lakshmi", Skills: []Skill{{"Ikat", 3}}, WeeklyCapacity: 10, Active: true},
		{Name: "Ravi", Skills: []Skill{{"ikat", 2}, {"jamdani", 1}}, WeeklyCapacity: 6, Active: true},
		{Name: "Sita", Skills: []Skill{{"ikat", 1}}, WeeklyCapacity: 4, Active: true},
		{Name: "Gopal", Skills: []Skill{{"jamdani", 3}}, WeeklyCapacity: 8, Active: true},
	} {
		if _, err := r.PutMember(m); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := r.PutOrder(Order{Buyer: "Store", Product: "Ikat saree", Skill: "IKAT", Quantity: 60,
		UnitPrice: 250000, Retention: 1000, Due: "2027-02-15"}); err != nil {
		t.Fatal(err)
	}
	return r
}

func quantities(p Plan) map[string]int {
	out := map[string]int{}
	for _, l := range p.Lines {
		out[l.Name] = l.Quantity
	}
	return out
}

func TestProportionalSplitFollowsFreeCapacity(t *testing.T) {
	r := fixture(t)
	p, err := r.PlanSplit("O-001", day0, Proportional)
	if err != nil {
		t.Fatal(err)
	}
	if p.Days != 35 || p.FinishBy != "2027-02-08" {
		t.Fatalf("days %d finish %s", p.Days, p.FinishBy)
	}
	// capacities 50, 30, 20 = 100 for 60 pieces → 30, 18, 12 exactly.
	got := quantities(p)
	if got["Lakshmi"] != 30 || got["Ravi"] != 18 || got["Sita"] != 12 || len(got) != 3 {
		t.Fatalf("split %v", got)
	}
	if p.Allocated != 60 || p.Shortfall != 0 {
		t.Fatalf("allocated %d shortfall %d", p.Allocated, p.Shortfall)
	}
	// Rate = 2500.00 less 10% = 2250.00; total = 60 × 2250.00.
	if p.Rate != 225000 || p.Total != 225000*60 {
		t.Fatalf("rate %s total %s", p.Rate, p.Total)
	}
	if len(p.Excluded) != 1 || !strings.Contains(p.Excluded[0].Reason, "skill") {
		t.Fatalf("excluded %+v", p.Excluded)
	}
}

func TestLargestRemainderAddsUpExactly(t *testing.T) {
	r := fixture(t)
	o, _ := r.Order("O-001")
	o.Quantity = 61
	if _, err := r.PutOrder(o); err != nil {
		t.Fatal(err)
	}
	p, _ := r.PlanSplit("O-001", day0, Proportional)
	// exact shares 30.5, 18.3, 12.2 → the .5 remainder takes the extra piece.
	got := quantities(p)
	if got["Lakshmi"] != 31 || got["Ravi"] != 18 || got["Sita"] != 12 {
		t.Fatalf("split %v", got)
	}
}

func TestMinimumGradeExcludes(t *testing.T) {
	r := fixture(t)
	o, _ := r.Order("O-001")
	o.MinGrade = 2
	_, _ = r.PutOrder(o)
	p, _ := r.PlanSplit("O-001", day0, Proportional)
	got := quantities(p)
	if _, ok := got["Sita"]; ok {
		t.Fatalf("grade-1 weaver given work: %v", got)
	}
	if got["Lakshmi"]+got["Ravi"] != 60 {
		t.Fatalf("split %v", got)
	}
}

func TestShortfallWhenCapacityRunsOut(t *testing.T) {
	r := fixture(t)
	o, _ := r.Order("O-001")
	o.Quantity = 130
	_, _ = r.PutOrder(o)
	p, _ := r.PlanSplit("O-001", day0, Proportional)
	if p.Allocated != 100 || p.Shortfall != 30 {
		t.Fatalf("allocated %d shortfall %d", p.Allocated, p.Shortfall)
	}
	if len(p.Warnings) == 0 {
		t.Fatal("expected a shortfall warning")
	}
}

func TestMinimumLotDropsSmallestShare(t *testing.T) {
	r := fixture(t)
	o, _ := r.Order("O-001")
	o.Quantity = 20
	o.MinLot = 5
	_, _ = r.PutOrder(o)
	// 20 over 50/30/20 → 10, 6, 4: Sita's 4 is under 5, so she drops and
	// 20 over 50/30 → 12.5, 7.5 → 13, 7 (tie on remainder goes to more capacity).
	p, _ := r.PlanSplit("O-001", day0, Proportional)
	got := quantities(p)
	if got["Lakshmi"] != 13 || got["Ravi"] != 7 || len(got) != 2 {
		t.Fatalf("split %v", got)
	}
	found := false
	for _, e := range p.Excluded {
		if e.Name == "Sita" && strings.Contains(e.Reason, "minimum lot") {
			found = true
		}
	}
	if !found {
		t.Fatalf("Sita should be excluded for the minimum lot: %+v", p.Excluded)
	}
}

func TestFewestFillsBiggestFirst(t *testing.T) {
	r := fixture(t)
	p, _ := r.PlanSplit("O-001", day0, Fewest)
	got := quantities(p)
	if got["Lakshmi"] != 50 || got["Ravi"] != 10 || len(got) != 2 {
		t.Fatalf("split %v", got)
	}
}

func TestExistingLoadReducesFreeCapacity(t *testing.T) {
	r := fixture(t)
	if _, err := r.PutOrder(Order{Product: "Ikat dupatta", Skill: "ikat", Quantity: 40, Due: "2027-03-01"}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.CommitSplit("O-002", []Allocation{{"M-001", 40}}, day0); err != nil {
		t.Fatal(err)
	}
	p, _ := r.PlanSplit("O-001", day0, Proportional)
	for _, l := range p.Lines {
		if l.Name == "Lakshmi" && (l.Load != 40 || l.Available != 10) {
			t.Fatalf("Lakshmi load %d available %d", l.Load, l.Available)
		}
	}
	// free capacity 10, 30, 20 = 60, exactly the order.
	got := quantities(p)
	if got["Lakshmi"] != 10 || got["Ravi"] != 30 || got["Sita"] != 20 {
		t.Fatalf("split %v", got)
	}
}

func TestPastFinishByMeansNoCapacity(t *testing.T) {
	r := fixture(t)
	p, _ := r.PlanSplit("O-001", time.Date(2027, 2, 10, 0, 0, 0, 0, time.UTC), Proportional)
	if p.Allocated != 0 || p.Shortfall != 60 || p.Days != 0 {
		t.Fatalf("%+v", p)
	}
}

func TestInactiveMemberIsLeftOut(t *testing.T) {
	r := fixture(t)
	m, _ := r.Member("M-001")
	m.Active = false
	_, _ = r.PutMember(m)
	p, _ := r.PlanSplit("O-001", day0, Proportional)
	if _, ok := quantities(p)["Lakshmi"]; ok {
		t.Fatal("inactive member was given work")
	}
}

func TestCommitThenResplitOnlyTheGap(t *testing.T) {
	r := fixture(t)
	p, _ := r.PlanSplit("O-001", day0, Proportional)
	lots := []Allocation{}
	for _, l := range p.Lines {
		lots = append(lots, Allocation{l.MemberID, l.Quantity})
	}
	subs, err := r.CommitSplit("O-001", lots, day0)
	if err != nil {
		t.Fatal(err)
	}
	if len(subs) != 3 || subs[0].ID != "O-001-01" || subs[0].Rate != 225000 {
		t.Fatalf("%+v", subs)
	}
	if r.Unallocated("O-001") != 0 {
		t.Fatal("order should be fully placed")
	}
	again, _ := r.PlanSplit("O-001", day0, Proportional)
	if again.ToAllocate != 0 || len(again.Lines) != 0 {
		t.Fatalf("nothing should be left to split: %+v", again)
	}

	// Sita delivers 12, 3 fail QC and she is done: 3 pieces open up again.
	s := subs[2]
	s.Status, s.Delivered, s.Accepted, s.Rejected = Checked, 12, 9, 3
	if _, err := r.UpdateSubOrder(s); err != nil {
		t.Fatal(err)
	}
	if r.Unallocated("O-001") != 3 {
		t.Fatalf("unallocated %d", r.Unallocated("O-001"))
	}
	if _, err := r.CommitSplit("O-001", []Allocation{{"M-001", 4}}, day0); err == nil {
		t.Fatal("committing more than is unallocated should fail")
	}
	more, err := r.CommitSplit("O-001", []Allocation{{"M-001", 3}}, day0)
	if err != nil || more[0].ID != "O-001-04" {
		t.Fatalf("%v %+v", err, more)
	}
}

func TestCommitRefusesWrongSkillAndDuplicates(t *testing.T) {
	r := fixture(t)
	if _, err := r.CommitSplit("O-001", []Allocation{{"M-004", 5}}, day0); err == nil {
		t.Fatal("a jamdani weaver should not be given ikat")
	}
	if _, err := r.CommitSplit("O-001", []Allocation{{"M-001", 5}, {"M-001", 5}}, day0); err == nil {
		t.Fatal("duplicate member should be refused")
	}
	if _, err := r.CommitSplit("O-001", []Allocation{{"M-001", 0}}, day0); err == nil {
		t.Fatal("zero lot should be refused")
	}
	if _, err := r.CommitSplit("O-001", nil, day0); err == nil {
		t.Fatal("empty split should be refused")
	}
}

func TestSplitIsDeterministic(t *testing.T) {
	r := New()
	for _, n := range []string{"C", "A", "B"} {
		_, _ = r.PutMember(Member{Name: n, Skills: []Skill{{"weave", 1}}, WeeklyCapacity: 7, Active: true})
	}
	_, _ = r.PutOrder(Order{Product: "Mat", Skill: "weave", Quantity: 10, Due: "2027-02-15"})
	first, _ := r.PlanSplit("O-001", day0, Proportional)
	for i := 0; i < 20; i++ {
		again, _ := r.PlanSplit("O-001", day0, Proportional)
		for j := range first.Lines {
			if first.Lines[j] != again.Lines[j] {
				t.Fatal("split changed between runs")
			}
		}
	}
	// equal capacity, 10 over 3: the lowest IDs take the extra pieces.
	if first.Lines[0].MemberID != "M-001" || first.Lines[0].Quantity != 4 || first.Lines[2].Quantity != 3 {
		t.Fatalf("%+v", first.Lines)
	}
}
