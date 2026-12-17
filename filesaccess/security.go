// Copyright (c) 2015-2026 MinIO, Inc.
//
// This file is part of MinIO Object Storage stack
//
// This program is free software: you can redistribute it and/or modify
// it under the terms of the GNU Affero General Public License as
// published by the Free Software Foundation, either version 3 of the
// License, or (at your option) any later version.
//
// This program is distributed in the hope that it will be useful,
// but WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
// GNU Affero General Public License for more details.
//
// You should have received a copy of the GNU Affero General Public License
// along with this program.  If not, see <http://www.gnu.org/licenses/>.

package filesaccess

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Flavor is an RPC security flavor a rule admits, spelled as the NFS client's
// sec= mount option spells it. Sys, Krb5, Krb5i and Krb5p are the values this
// version knows; a rule decoded from a reply keeps any other value as it was
// sent, as it does an Access.
type Flavor string

// The security flavors a rule can admit.
const (
	// Sys trusts the uid and gids the client sends (AUTH_SYS).
	Sys Flavor = "sys"

	// Krb5 authenticates the user with Kerberos (RPCSEC_GSS).
	Krb5 Flavor = "krb5"

	// Krb5i adds integrity protection to Krb5.
	Krb5i Flavor = "krb5i"

	// Krb5p adds privacy, encrypting every request, to Krb5i.
	Krb5p Flavor = "krb5p"
)

// String returns the flavor as it is written.
func (f Flavor) String() string { return string(f) }

// Known reports whether f is Sys, Krb5, Krb5i or Krb5p.
func (f Flavor) Known() bool {
	switch f {
	case Sys, Krb5, Krb5i, Krb5p:
		return true
	}
	return false
}

// ParseFlavor reads a security flavor. Only the lower-case spellings are
// accepted.
func ParseFlavor(s string) (Flavor, error) {
	if f := Flavor(s); f.Known() {
		return f, nil
	}
	return "", fmt.Errorf("%q is not a security flavor; want sys, krb5, krb5i or krb5p", s)
}

// ParseFlavors reads security flavors joined by commas, with no spaces, as in
// "krb5,krb5p". It refuses an empty list, an unknown flavor and a flavor named
// twice.
func ParseFlavors(s string) ([]Flavor, error) {
	if s == "" {
		return nil, errors.New("no security flavor given; want sys, krb5, krb5i or krb5p")
	}
	var sec []Flavor
	for word := range strings.SplitSeq(s, ",") {
		f, err := ParseFlavor(word)
		if err != nil {
			return nil, err
		}
		sec = append(sec, f)
	}
	return sec, CheckFlavors(sec)
}

// CheckFlavors refuses an unknown flavor and a flavor named twice. An empty
// list is valid.
func CheckFlavors(sec []Flavor) error {
	if err := checkSec(sec); err != nil {
		return err
	}
	for _, f := range sec {
		if !f.Known() {
			return fmt.Errorf("%q is not a security flavor; want sys, krb5, krb5i or krb5p", string(f))
		}
	}
	return nil
}

// FormatFlavors writes sec as ParseFlavors reads it.
func FormatFlavors(sec []Flavor) string {
	words := make([]string, len(sec))
	for i, f := range sec {
		words[i] = string(f)
	}
	return strings.Join(words, ",")
}

// XprtSec is the transport security a rule requires, spelled as the NFS
// client's xprtsec= mount option spells it. TLS and MTLS are the values this
// version knows. The empty value requires none, so a client may connect with
// or without TLS.
type XprtSec string

// The transport security a rule can require.
const (
	// TLS requires RPC-over-TLS (RFC 9289).
	TLS XprtSec = "tls"

	// MTLS requires RPC-over-TLS with a client certificate.
	MTLS XprtSec = "mtls"
)

// String returns the transport security as it is written.
func (x XprtSec) String() string { return string(x) }

// Known reports whether x is TLS or MTLS.
func (x XprtSec) Known() bool {
	return x == TLS || x == MTLS
}

// ParseXprtSec reads a transport security requirement. Only the lower-case
// spellings are accepted.
func ParseXprtSec(s string) (XprtSec, error) {
	if x := XprtSec(s); x.Known() {
		return x, nil
	}
	return "", fmt.Errorf("%q is not a transport security; want tls or mtls", s)
}

// checkSec refuses an empty flavor and a flavor named twice.
func checkSec(sec []Flavor) error {
	for i, f := range sec {
		if f == "" {
			return errors.New("a rule names an empty security flavor")
		}
		if slices.Index(sec, f) < i {
			return fmt.Errorf("security flavor %q appears twice", string(f))
		}
	}
	return nil
}

// parseSecurity reads the SECURITY field of a rules file: security flavors and
// at most one transport security, joined by commas, in any order.
func parseSecurity(field string) ([]Flavor, XprtSec, []error) {
	var (
		sec  []Flavor
		xprt XprtSec
		errs []error
	)
	for word := range strings.SplitSeq(field, ",") {
		if f, err := ParseFlavor(word); err == nil {
			if slices.Contains(sec, f) {
				errs = append(errs, fmt.Errorf("security flavor %q appears twice", word))
				continue
			}
			sec = append(sec, f)
			continue
		}
		x, err := ParseXprtSec(word)
		if err != nil {
			errs = append(errs, fmt.Errorf("%q is neither a security flavor (sys, krb5, krb5i, krb5p) nor a transport security (tls, mtls)", word))
			continue
		}
		if xprt != "" {
			errs = append(errs, fmt.Errorf("transport security %q follows %q; a rule requires at most one", word, string(xprt)))
			continue
		}
		xprt = x
	}
	return sec, xprt, errs
}

// formatSecurity writes the SECURITY field of a rules file, flavors first, or
// "" when the rule sets neither.
func formatSecurity(sec []Flavor, xprt XprtSec) string {
	words := make([]string, 0, len(sec)+1)
	for _, f := range sec {
		words = append(words, string(f))
	}
	if xprt != "" {
		words = append(words, string(xprt))
	}
	return strings.Join(words, ",")
}
