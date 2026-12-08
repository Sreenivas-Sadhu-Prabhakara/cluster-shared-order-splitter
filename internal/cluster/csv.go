package cluster

import (
	"encoding/csv"
	"io"
	"strconv"
	"strings"
)

// safeCell stops a spreadsheet treating a member's name or a note as a
// formula when the file is opened.
func safeCell(s string) string {
	if s != "" && strings.ContainsRune("=+-@\t\r", rune(s[0])) {
		return "'" + s
	}
	return s
}

// WritePayoutCSV writes the payout sheet for an order: one row per member lot
// and a total row.
func WritePayoutCSV(w io.Writer, p Payout) error {
	out := csv.NewWriter(w)
	_ = out.Write([]string{"order", "sub-order", "member", "tax id", "tax registered", "accepted pieces",
		"rate " + p.Currency, "gross " + p.Currency, "tax " + p.Currency, "advance " + p.Currency,
		"payable " + p.Currency, "status", "paid on"})
	for _, l := range p.Lines {
		_ = out.Write([]string{p.OrderID, l.SubOrderID, safeCell(l.MemberName), safeCell(l.TaxID),
			strconv.FormatBool(l.TaxRegistered), strconv.Itoa(l.Accepted), l.Rate.String(),
			l.Gross.String(), l.Tax.String(), l.Advance.String(), l.Payable.String(), string(l.Status), l.PaidOn})
	}
	_ = out.Write([]string{p.OrderID, "TOTAL", "", "", "", "", "", p.Gross.String(), p.Tax.String(),
		p.Advances.String(), p.Payable.String(), "", ""})
	out.Flush()
	return out.Error()
}

// WriteDispatchCSV writes the consolidation as a packing list: which member's
// accepted pieces make up the consignment.
func WriteDispatchCSV(w io.Writer, o Order, c Consolidation) error {
	out := csv.NewWriter(w)
	_ = out.Write([]string{"order", "buyer", "product", "sub-order", "member", "assigned", "delivered",
		"accepted", "rejected", "remaining", "status", "qc notes"})
	for _, l := range c.Lines {
		_ = out.Write([]string{o.ID, safeCell(o.Buyer), safeCell(o.Product), l.ID, safeCell(l.MemberName),
			strconv.Itoa(l.Quantity), strconv.Itoa(l.Delivered), strconv.Itoa(l.Accepted),
			strconv.Itoa(l.Rejected), strconv.Itoa(l.Remaining), string(l.Status), safeCell(l.QCNotes)})
	}
	_ = out.Write([]string{o.ID, "", "", "TOTAL", "", strconv.Itoa(c.Placed), strconv.Itoa(c.Delivered),
		strconv.Itoa(c.Accepted), strconv.Itoa(c.Rejected), strconv.Itoa(c.Outstanding), c.State,
		"dispatchable " + strconv.Itoa(c.Dispatchable) + " of " + strconv.Itoa(c.Ordered)})
	out.Flush()
	return out.Error()
}
