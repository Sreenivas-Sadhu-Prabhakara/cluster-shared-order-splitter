package cluster

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// Money is an amount in minor units — paise for rupees, centavos for pesos.
// Every amount in the tool is an integer of these. Nothing about money is ever
// held in a binary float, so a payout sheet adds up to the last paisa.
type Money int64

// maxMoney keeps every multiplication in this package (quantity × rate,
// amount × basis points) comfortably inside int64.
const maxMoney Money = 1_000_000_000_000_00 // one trillion in major units

// ParseMoney reads an amount typed the way people type it: "1250", "1,250.50",
// "₹ 1250.5", "PHP 99.95". At most two decimal places; anything finer is
// refused rather than rounded, because a rate typed as 12.345 is a typing
// mistake, not an instruction.
func ParseMoney(raw string) (Money, error) {
	s := strings.TrimSpace(raw)
	for _, cut := range []string{"₹", "₱", "Rs.", "Rs", "INR", "PHP", "P ", ","} {
		s = strings.ReplaceAll(s, cut, "")
	}
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, nil
	}
	negative := false
	if strings.HasPrefix(s, "-") {
		negative = true
		s = s[1:]
	}
	whole, frac, hasDot := strings.Cut(s, ".")
	if whole == "" {
		whole = "0"
	}
	if hasDot && (frac == "" || len(frac) > 2) {
		return 0, fmt.Errorf("%q: give an amount with at most two decimal places", raw)
	}
	for len(frac) < 2 {
		frac += "0"
	}
	if !allDigits(whole) || !allDigits(frac) || len(whole) > 15 {
		return 0, fmt.Errorf("%q is not an amount", raw)
	}
	major, _ := strconv.ParseInt(whole, 10, 64)
	minor, _ := strconv.ParseInt(frac, 10, 64)
	m := Money(major*100 + minor)
	if m > maxMoney {
		return 0, fmt.Errorf("%q is larger than this tool handles", raw)
	}
	if negative {
		m = -m
	}
	return m, nil
}

func allDigits(s string) bool {
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return s != ""
}

// String renders the amount with two decimals and no currency sign, e.g.
// "-1234.05". Grouping is left to the interface.
func (m Money) String() string {
	sign := ""
	v := int64(m)
	if v < 0 {
		sign = "-"
		v = -v
	}
	return fmt.Sprintf("%s%d.%02d", sign, v/100, v%100)
}

// MarshalJSON writes the amount as a decimal string, so no client ever has to
// parse it into a float to show it.
func (m Money) MarshalJSON() ([]byte, error) { return json.Marshal(m.String()) }

// UnmarshalJSON accepts a decimal string ("12.50") or a bare JSON integer of
// major units. A JSON number with a fraction is refused: it has already been
// through a float on the way here.
func (m *Money) UnmarshalJSON(raw []byte) error {
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		v, err := ParseMoney(s)
		if err != nil {
			return err
		}
		*m = v
		return nil
	}
	text := strings.TrimSpace(string(raw))
	if strings.ContainsAny(text, ".eE") {
		return errors.New("send amounts as strings such as \"12.50\", not as fractional numbers")
	}
	v, err := ParseMoney(text)
	if err != nil {
		return err
	}
	*m = v
	return nil
}

// BasisPoints is a rate in hundredths of a per cent: 500 is 5%, 10000 is 100%.
type BasisPoints int64

// Validate refuses a rate outside nought to one hundred per cent.
func (b BasisPoints) Validate(what string) error {
	if b < 0 || b > 10000 {
		return fmt.Errorf("%s must be between 0 and 100 per cent (0–10000 basis points), not %d", what, b)
	}
	return nil
}

// Percent renders the rate as a percentage, e.g. 1250 → "12.5".
func (b BasisPoints) Percent() string {
	s := fmt.Sprintf("%d.%02d", b/100, b%100)
	s = strings.TrimRight(s, "0")
	return strings.TrimSuffix(s, ".")
}

// ApplyRate is amount × rate, rounded half away from zero to the minor unit.
// This is the one place a percentage of money is taken.
func ApplyRate(amount Money, rate BasisPoints) Money {
	product := int64(amount) * int64(rate)
	if product >= 0 {
		return Money((product + 5000) / 10000)
	}
	return Money(-((-product + 5000) / 10000))
}

// Times is amount × an integer count of pieces.
func (m Money) Times(pieces int) Money { return m * Money(pieces) }
