package cluster

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestParseMoney(t *testing.T) {
	cases := map[string]Money{
		"1250": 125000, "1,250.50": 125050, "₹ 99.5": 9950, "PHP 0.05": 5, "": 0, "-3.10": -310, ".75": 75,
	}
	for in, want := range cases {
		got, err := ParseMoney(in)
		if err != nil || got != want {
			t.Errorf("ParseMoney(%q) = %d, %v; want %d", in, got, err, want)
		}
	}
	for _, bad := range []string{"12.345", "abc", "1.", "1e5", "12.3.4"} {
		if _, err := ParseMoney(bad); err == nil {
			t.Errorf("ParseMoney(%q) should fail", bad)
		}
	}
	if Money(-5).String() != "-0.05" || Money(123456).String() != "1234.56" {
		t.Fatal("String")
	}
}

func TestMoneyJSONRoundTrip(t *testing.T) {
	var v struct{ A, B Money }
	if err := json.Unmarshal([]byte(`{"A":"12.30","B":7}`), &v); err != nil || v.A != 1230 || v.B != 700 {
		t.Fatalf("%v %+v", err, v)
	}
	if err := json.Unmarshal([]byte(`{"A":12.3}`), &v); err == nil {
		t.Fatal("a fractional JSON number should be refused")
	}
	raw, _ := json.Marshal(v)
	if string(raw) != `{"A":"12.30","B":"7.00"}` {
		t.Fatal(string(raw))
	}
}

func TestApplyRateRoundsHalfUp(t *testing.T) {
	if ApplyRate(1010, 500) != 51 { // 50.5 paise → 51
		t.Fatal(ApplyRate(1010, 500))
	}
	if ApplyRate(1009, 500) != 50 { // 50.45 → 50
		t.Fatal(ApplyRate(1009, 500))
	}
	if ApplyRate(-1010, 500) != -51 {
		t.Fatal("negative")
	}
	if BasisPoints(1250).Percent() != "12.5" || BasisPoints(500).Percent() != "5" {
		t.Fatal("Percent")
	}
}

func TestIdentifiers(t *testing.T) {
	if err := CheckGSTIN("27AAPFU0939F1ZV"); err != nil {
		t.Fatal(err)
	}
	if err := CheckGSTIN("27AAPFU0939F1ZW"); err == nil || !strings.Contains(err.Error(), "check character") {
		t.Fatal("a wrong check character should fail")
	}
	if err := CheckGSTIN("27AAPFU0939F1Z"); err == nil {
		t.Fatal("short GSTIN")
	}
	if CheckUdyam("UDYAM-KA-03-0012345") != nil || CheckUdyam("UDYAM-KA-3-12345") == nil {
		t.Fatal("Udyam")
	}
	if CheckPHTIN("123-456-789-000") != nil || CheckPHTIN("123456789") != nil || CheckPHTIN("12345") == nil {
		t.Fatal("TIN")
	}
	r := New()
	if _, err := r.PutMember(Member{Name: "X", TaxID: "27AAPFU0939F1ZW"}); err == nil {
		t.Fatal("bad GSTIN on a member should be refused")
	}
	r.Settings.Market = Philippines
	if _, err := r.PutMember(Member{Name: "X", Udyam: "UDYAM-KA-03-0012345"}); err == nil {
		t.Fatal("Udyam on a Philippine member should be refused")
	}
}

// committed is the fixture with the 60 sarees split 30 / 18 / 12.
func committed(t *testing.T) *Register {
	t.Helper()
	r := fixture(t)
	if _, err := r.CommitSplit("O-001", []Allocation{{"M-001", 30}, {"M-002", 18}, {"M-003", 12}}, day0); err != nil {
		t.Fatal(err)
	}
	return r
}

func update(t *testing.T, r *Register, id string, f func(*SubOrder)) {
	t.Helper()
	for _, s := range r.SubOrders {
		if s.ID == id {
			f(&s)
			if _, err := r.UpdateSubOrder(s); err != nil {
				t.Fatal(err)
			}
			return
		}
	}
	t.Fatalf("no %s", id)
}

func TestSubOrderValidation(t *testing.T) {
	r := committed(t)
	s := r.SubOrders[0]
	s.Delivered, s.Accepted, s.Rejected = 10, 8, 3
	if _, err := r.UpdateSubOrder(s); err == nil {
		t.Fatal("accepted + rejected > delivered")
	}
	s.Delivered, s.Accepted, s.Rejected = 40, 31, 0
	if _, err := r.UpdateSubOrder(s); err == nil {
		t.Fatal("accepted > quantity")
	}
	s = r.SubOrders[0]
	s.Status = Checked
	if _, err := r.UpdateSubOrder(s); err == nil {
		t.Fatal("checked with nothing delivered")
	}
	s.Status = "done"
	if _, err := r.UpdateSubOrder(s); err == nil {
		t.Fatal("unknown status")
	}
	update(t, r, "O-001-01", func(s *SubOrder) { s.Status, s.Delivered, s.Accepted = Paid, 30, 30 })
	s = r.SubOrders[0]
	s.Status = Weaving
	if _, err := r.UpdateSubOrder(s); err == nil {
		t.Fatal("a paid sub-order cannot be reopened")
	}
	if err := r.RemoveOrder("O-001"); err == nil {
		t.Fatal("an order with paid members cannot be deleted")
	}
	if err := r.RemoveMember("M-001"); err == nil {
		t.Fatal("a member with sub-orders cannot be deleted")
	}
}

func TestConsolidation(t *testing.T) {
	r := committed(t)
	update(t, r, "O-001-01", func(s *SubOrder) { s.Status, s.Delivered, s.Accepted, s.Rejected = Checked, 30, 28, 2 })
	update(t, r, "O-001-02", func(s *SubOrder) { s.Status, s.Delivered, s.Accepted = Delivered, 10, 10 })
	c, err := r.Consolidate("O-001", time.Date(2027, 2, 9, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if c.Accepted != 38 || c.Rejected != 2 || c.Outstanding != 8+12 || c.Placed != 28+18+12 || c.Unallocated != 2 {
		t.Fatalf("%+v", c)
	}
	if c.PassRate != 9500 || c.State != "in-progress" || c.Dispatchable != 38 {
		t.Fatalf("%+v", c)
	}
	late := 0
	for _, l := range c.Lines {
		if l.Late {
			late++
		}
	}
	if late != 2 { // Ravi and Sita are open past 8 February
		t.Fatalf("late %d", late)
	}

	update(t, r, "O-001-02", func(s *SubOrder) { s.Status, s.Delivered, s.Accepted = Checked, 18, 18 })
	update(t, r, "O-001-03", func(s *SubOrder) { s.Status, s.Delivered, s.Accepted = Cancelled, 0, 0 })
	c, _ = r.Consolidate("O-001", day0)
	if c.State != "short" || c.Unallocated != 14 {
		t.Fatalf("%+v", c)
	}
	_, _ = r.CommitSplit("O-001", []Allocation{{"M-001", 14}}, day0)
	update(t, r, "O-001-04", func(s *SubOrder) { s.Status, s.Delivered, s.Accepted = Checked, 14, 14 })
	c, _ = r.Consolidate("O-001", day0)
	if c.State != "ready" || c.Dispatchable != 60 {
		t.Fatalf("%+v", c)
	}
}

func TestPayout(t *testing.T) {
	r := committed(t)
	r.Settings.MemberTaxRate = 500 // the owner's figure
	m, _ := r.Member("M-002")
	m.TaxRegistered = true
	_, _ = r.PutMember(m)

	update(t, r, "O-001-01", func(s *SubOrder) {
		s.Status, s.Delivered, s.Accepted, s.Advance = Paid, 30, 30, 1000000
	})
	update(t, r, "O-001-02", func(s *SubOrder) { s.Status, s.Delivered, s.Accepted, s.Rejected = Checked, 18, 17, 1 })
	update(t, r, "O-001-03", func(s *SubOrder) { s.Advance = 500000 })

	p, err := r.ComputePayout("O-001")
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Lines) != 3 {
		t.Fatalf("%+v", p.Lines)
	}
	l1, l2, l3 := p.Lines[0], p.Lines[1], p.Lines[2]
	// Lakshmi: 30 × 2250 = 67,500 − 10,000 advance.
	if l1.Gross != 6750000 || l1.Tax != 0 || l1.Payable != 5750000 {
		t.Fatalf("%+v", l1)
	}
	// Ravi: 17 × 2250 = 38,250 + 5% = 1,912.50.
	if l2.Gross != 3825000 || l2.Tax != 191250 || l2.Payable != 4016250 {
		t.Fatalf("%+v", l2)
	}
	// Sita: nothing accepted yet, 5,000 advanced: owes it back for now.
	if l3.Payable != -500000 {
		t.Fatalf("%+v", l3)
	}
	if p.AlreadyPaid != 5750000 || p.StillDue != 4016250-500000 || p.Payable != p.AlreadyPaid+p.StillDue {
		t.Fatalf("%+v", p)
	}
	// Revenue 47 × 2500 = 117,500; members gross 47 × 2250 = 105,750; retained 11,750.
	if p.Revenue != 11750000 || p.Retained != 1175000 {
		t.Fatalf("revenue %s retained %s", p.Revenue, p.Retained)
	}
	if len(p.Notes) < 2 {
		t.Fatalf("notes %v", p.Notes)
	}

	var buf bytes.Buffer
	if err := WritePayoutCSV(&buf, p); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "O-001-02,Ravi,,true,17,2250.00,38250.00,1912.50,0.00,40162.50,checked") {
		t.Fatal(buf.String())
	}
}

func TestMemberRateOverrideAndStats(t *testing.T) {
	r := fixture(t)
	o, _ := r.Order("O-001")
	o.MemberRate = 200000
	_, _ = r.PutOrder(o)
	if o.RateForMembers() != 200000 {
		t.Fatal("override ignored")
	}
	_, _ = r.CommitSplit("O-001", []Allocation{{"M-001", 10}}, day0)
	update(t, r, "O-001-01", func(s *SubOrder) { s.Status, s.Delivered, s.Accepted, s.Rejected = Checked, 10, 8, 2 })
	st := r.Stats()[0]
	if st.PassRate != 8000 || st.Earned["INR"] != 1600000 || st.Load != 0 {
		t.Fatalf("%+v", st)
	}
}

func TestCSVCellsCannotBeFormulas(t *testing.T) {
	r := committed(t)
	m, _ := r.Member("M-001")
	m.Name = "=HYPERLINK(\"x\")"
	_, _ = r.PutMember(m)
	update(t, r, "O-001-01", func(s *SubOrder) { s.Status, s.Delivered, s.Accepted = Checked, 1, 1 })
	o, _ := r.Order("O-001")
	c, _ := r.Consolidate("O-001", day0)
	var buf bytes.Buffer
	_ = WriteDispatchCSV(&buf, o, c)
	if !strings.Contains(buf.String(), "'=HYPERLINK") {
		t.Fatal(buf.String())
	}
}

func TestOrderValidation(t *testing.T) {
	r := New()
	bad := []Order{
		{Skill: "x", Quantity: 1, Due: "2027-01-01"},
		{Product: "p", Quantity: 1, Due: "2027-01-01"},
		{Product: "p", Skill: "x", Due: "2027-01-01"},
		{Product: "p", Skill: "x", Quantity: 1},
		{Product: "p", Skill: "x", Quantity: 1, Due: "1/1/27"},
		{Product: "p", Skill: "x", Quantity: 1, Due: "2027-01-01", Retention: 10001},
		{Product: "p", Skill: "x", Quantity: 1, Due: "2027-01-01", Currency: "USD"},
		{Product: "p", Skill: "x", Quantity: 5, Due: "2027-01-01", MinLot: 6},
	}
	for i, o := range bad {
		if _, err := r.PutOrder(o); err == nil {
			t.Errorf("case %d should fail", i)
		}
	}
	o, err := r.PutOrder(Order{Product: "p", Skill: "x", Quantity: 1, Due: "2027-01-01"})
	if err != nil || o.Currency != "INR" || o.MinGrade != 1 {
		t.Fatalf("%v %+v", err, o)
	}
}
