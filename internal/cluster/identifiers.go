package cluster

import (
	"fmt"
	"regexp"
	"strings"
)

// These checks catch typing mistakes in identifiers the cluster records. They
// check shape only; they do not and cannot tell you a number is registered.

var (
	gstinShape = regexp.MustCompile(`^[0-9]{2}[A-Z]{5}[0-9]{4}[A-Z][0-9A-Z]Z[0-9A-Z]$`)
	udyamShape = regexp.MustCompile(`^UDYAM-[A-Z]{2}-[0-9]{2}-[0-9]{7}$`)
	phTINShape = regexp.MustCompile(`^[0-9]{9}([0-9]{3}|[0-9]{5})?$`)
)

const base36 = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZ"

// CheckGSTIN validates the shape and the check character of a 15-character
// Indian GSTIN: two-digit state code, the holder's PAN, an entity number, the
// letter Z, and a base-36 check character over the first fourteen.
func CheckGSTIN(gstin string) error {
	g := strings.ToUpper(strings.TrimSpace(gstin))
	if !gstinShape.MatchString(g) {
		return fmt.Errorf("GSTIN %q does not have the 15-character shape (state code, PAN, entity, Z, check)", gstin)
	}
	if want := gstinCheckChar(g[:14]); g[14] != want {
		return fmt.Errorf("GSTIN %q fails its check character (expected %c at the end); look for a typing mistake", gstin, want)
	}
	return nil
}

func gstinCheckChar(first14 string) byte {
	sum := 0
	for i := 0; i < 14; i++ {
		value := strings.IndexByte(base36, first14[i])
		product := value * (i%2 + 1)
		sum += product/36 + product%36
	}
	return base36[(36-sum%36)%36]
}

// CheckUdyam validates the shape of a Udyam registration number,
// UDYAM-XX-00-0000000.
func CheckUdyam(udyam string) error {
	u := strings.ToUpper(strings.TrimSpace(udyam))
	if !udyamShape.MatchString(u) {
		return fmt.Errorf("Udyam number %q is not in the form UDYAM-XX-00-0000000", udyam)
	}
	return nil
}

// CheckPHTIN validates the shape of a Philippine TIN: nine digits, optionally
// followed by a three- or five-digit branch code, with or without dashes.
func CheckPHTIN(tin string) error {
	digits := strings.NewReplacer("-", "", " ", "").Replace(strings.TrimSpace(tin))
	if !phTINShape.MatchString(digits) {
		return fmt.Errorf("TIN %q is not nine digits with an optional three- or five-digit branch code", tin)
	}
	return nil
}

// checkIdentifiers applies whichever checks fit the market. Empty fields are
// fine: none of these is required to use the tool.
func checkIdentifiers(market Market, taxID, udyam string) error {
	if taxID != "" {
		var err error
		if market == Philippines {
			err = CheckPHTIN(taxID)
		} else {
			err = CheckGSTIN(taxID)
		}
		if err != nil {
			return err
		}
	}
	if udyam != "" {
		if market == Philippines {
			return fmt.Errorf("Udyam registration is Indian; leave it empty for a Philippine cluster")
		}
		return CheckUdyam(udyam)
	}
	return nil
}
