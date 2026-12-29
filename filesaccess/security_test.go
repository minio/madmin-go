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
	"bytes"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
)

// securityRules is a rule list that uses every security form.
func securityRules(t *testing.T) []Rule {
	t.Helper()
	return []Rule{
		{Clients: mustClients(t, "10.1.0.0/16"), Access: RW, Sec: []Flavor{Krb5p}},
		{Clients: mustClients(t, "@contractors"), Access: RO, Sec: []Flavor{Krb5i, Krb5p}, XprtSec: TLS},
		{Clients: mustClients(t, "10.9.9.9"), Access: None},
		{Clients: mustClients(t, "*"), Access: RO, XprtSec: MTLS},
	}
}

func TestParseSecurity(t *testing.T) {
	const file = "10.1.0.0/16     rw    krb5p\n" +
		"@contractors    ro    tls,krb5i,krb5p   # transport first is fine\n" +
		"10.9.9.9        none\n" +
		"*               ro    mtls\n"
	rules, err := Parse(strings.NewReader(file), "rules.txt")
	if err != nil {
		t.Fatal(err)
	}
	if want := securityRules(t); !slices.EqualFunc(rules.All(), want, Rule.Equal) {
		t.Fatalf("Parse = %v, want %v", rules.All(), want)
	}
}

func TestParseSecurityErrors(t *testing.T) {
	const file = "a.example.com    rw    krb6\n" + // 1
		"b.example.com    rw    krb5,krb5\n" + // 2
		"c.example.com    rw    tls,mtls\n" + // 3
		"d.example.com    rw    krb5,\n" + // 4
		"e.example.com    rw    KRB5\n" + // 5
		"f.example.com    rw    sys extra\n" + // 6
		"g.example.com    b.example.com    krb5\n" // 7
	_, err := Parse(strings.NewReader(file), "rules.txt")
	var errs LineErrors
	if !errors.As(err, &errs) {
		t.Fatalf("Parse error = %v (%T), want LineErrors", err, err)
	}
	want := []string{
		`rules.txt:1: "krb6" is neither a security flavor (sys, krb5, krb5i, krb5p) nor a transport security (tls, mtls)`,
		`rules.txt:2: security flavor "krb5" appears twice`,
		`rules.txt:3: transport security "mtls" follows "tls"; a rule requires at most one`,
		`rules.txt:4: "" is neither a security flavor (sys, krb5, krb5i, krb5p) nor a transport security (tls, mtls)`,
		`rules.txt:5: "KRB5" is neither a security flavor (sys, krb5, krb5i, krb5p) nor a transport security (tls, mtls)`,
		`rules.txt:6: want CLIENTS then ACCESS, and optionally SECURITY and squash=MODE; found 4 fields (client specifications, and SECURITY words, are joined by commas, with no spaces, and squash=MODE comes last)`,
		`rules.txt:7: "b.example.com" is not an access type; want rw, ro or none`,
	}
	got := strings.Split(err.Error(), "\n")
	if !slices.Equal(got, want) {
		t.Fatalf("Parse errors:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestFormatSecurity(t *testing.T) {
	var b bytes.Buffer
	if err := Format(&b, "", securityRules(t)); err != nil {
		t.Fatal(err)
	}
	const want = "10.1.0.0/16     rw      krb5p\n" +
		"@contractors    ro      krb5i,krb5p,tls\n" +
		"10.9.9.9        none\n" +
		"*               ro      mtls\n"
	if b.String() != want {
		t.Fatalf("Format =\n%s\nwant:\n%s", b.String(), want)
	}
	back, err := Parse(&b, "formatted")
	if err != nil {
		t.Fatalf("Parse(Format) = %v", err)
	}
	if !slices.EqualFunc(back.All(), securityRules(t), Rule.Equal) {
		t.Fatalf("Parse(Format) = %v, want %v", back.All(), securityRules(t))
	}
}

func TestFormatRefusesUnknownSecurity(t *testing.T) {
	for _, rule := range []Rule{
		{Clients: mustClients(t, "*"), Access: RW, Sec: []Flavor{"krb6"}},
		{Clients: mustClients(t, "*"), Access: RW, XprtSec: "quic"},
	} {
		if err := Format(&bytes.Buffer{}, "", []Rule{rule}); err == nil {
			t.Fatalf("Format(%v) = nil, want an error", rule)
		}
	}
}

func TestRulesJSONSecurity(t *testing.T) {
	const body = `[
  {"clients": ["10.1.0.0/16"], "accessType": "rw", "sec": ["krb5p"]},
  {"clients": ["@contractors"], "accessType": "ro", "sec": ["krb5i", "krb5p"], "xprtsec": "tls"},
  {"clients": ["10.9.9.9"], "accessType": "none"},
  {"clients": ["*"], "accessType": "ro", "xprtsec": "mtls"}
]`
	var rules Rules
	if err := json.Unmarshal([]byte(body), &rules); err != nil {
		t.Fatal(err)
	}
	if want := securityRules(t); !slices.EqualFunc(rules.All(), want, Rule.Equal) {
		t.Fatalf("Unmarshal = %v, want %v", rules.All(), want)
	}
	out, err := json.Marshal(rules)
	if err != nil {
		t.Fatal(err)
	}
	const want = `[{"clients":["10.1.0.0/16"],"accessType":"rw","sec":["krb5p"]},` +
		`{"clients":["@contractors"],"accessType":"ro","sec":["krb5i","krb5p"],"xprtsec":"tls"},` +
		`{"clients":["10.9.9.9"],"accessType":"none"},` +
		`{"clients":["*"],"accessType":"ro","xprtsec":"mtls"}]`
	if string(out) != want {
		t.Fatalf("Marshal =\n%s\nwant:\n%s", out, want)
	}
}

func TestRulesJSONSecurityErrors(t *testing.T) {
	for _, tc := range []struct{ body, want string }{
		{`[{"clients":["*"],"accessType":"rw","sec":["krb6"]}]`, `rule 1: "krb6" is not a security flavor; want sys, krb5, krb5i or krb5p`},
		{`[{"clients":["*"],"accessType":"rw","sec":["krb5","krb5"]}]`, `rule 1: security flavor "krb5" appears twice`},
		{`[{"clients":["*"],"accessType":"rw","sec":"krb5"}]`, `rule 1: a rule's sec is an array of strings`},
		{`[{"clients":["*"],"accessType":"rw","xprtsec":"quic"}]`, `rule 1: "quic" is not a transport security; want tls or mtls`},
		{`[{"clients":["*"],"accessType":"rw","xprtsec":""}]`, `rule 1: a rule's xprtsec is a non-empty string`},
	} {
		var rules Rules
		err := json.Unmarshal([]byte(tc.body), &rules)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("Unmarshal(%s) = %v, want an error containing %q", tc.body, err, tc.want)
		}
	}
}

// TestRuleJSONKeepsUnknownSecurity checks that a reply's flavor or transport
// security this version does not know survives a decode and an encode, and
// that NewRules lets it through for AIStor to check.
func TestRuleJSONKeepsUnknownSecurity(t *testing.T) {
	const reply = `{"clients":["*"],"accessType":"rw","sec":["krb5p","krb6"],"xprtsec":"quic"}`
	var rule Rule
	if err := json.Unmarshal([]byte(reply), &rule); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(rule.Sec, []Flavor{Krb5p, "krb6"}) || rule.XprtSec != "quic" {
		t.Fatalf("decoded Sec %v XprtSec %q", rule.Sec, rule.XprtSec)
	}
	if _, err := NewRules([]Rule{rule}); err != nil {
		t.Fatalf("NewRules = %v", err)
	}
	out, err := json.Marshal(rule)
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != reply {
		t.Fatalf("Marshal = %s, want %s", out, reply)
	}
}

func TestRuleEqualSecurity(t *testing.T) {
	base := Rule{Clients: mustClients(t, "*"), Access: RW, Sec: []Flavor{Krb5i, Krb5p}, XprtSec: TLS}
	for _, other := range []Rule{
		{Clients: mustClients(t, "*"), Access: RW, Sec: []Flavor{Krb5p, Krb5i}, XprtSec: TLS},
		{Clients: mustClients(t, "*"), Access: RW, Sec: []Flavor{Krb5i, Krb5p}},
		{Clients: mustClients(t, "*"), Access: RW, XprtSec: TLS},
	} {
		if base.Equal(other) {
			t.Errorf("%v.Equal(%v) = true, want false", base, other)
		}
	}
	if !base.Equal(cloneRules([]Rule{base})[0]) {
		t.Error("a rule is not Equal to its clone")
	}
	if !base.HasSecurity() || (Rule{Clients: base.Clients, Access: RW}).HasSecurity() {
		t.Error("HasSecurity does not tell a rule with security from one without")
	}
}

func TestParseFlavors(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want []Flavor
	}{
		{"sys", []Flavor{Sys}},
		{"krb5p", []Flavor{Krb5p}},
		{"krb5,krb5i,krb5p", []Flavor{Krb5, Krb5i, Krb5p}},
		{"sys,krb5", []Flavor{Sys, Krb5}},
	} {
		got, err := ParseFlavors(tc.in)
		if err != nil {
			t.Fatalf("ParseFlavors(%q): %v", tc.in, err)
		}
		if !slices.Equal(got, tc.want) {
			t.Fatalf("ParseFlavors(%q) = %v, want %v", tc.in, got, tc.want)
		}
		if s := FormatFlavors(got); s != tc.in {
			t.Fatalf("FormatFlavors(%v) = %q, want %q", got, s, tc.in)
		}
	}
	for _, in := range []string{"", "krb5,", "KRB5", "krb5 krb5p", "tls", "krb5,krb5", "bogus"} {
		if got, err := ParseFlavors(in); err == nil {
			t.Fatalf("ParseFlavors(%q) = %v, want an error", in, got)
		}
	}
}

func TestCheckFlavors(t *testing.T) {
	if err := CheckFlavors(nil); err != nil {
		t.Fatalf("CheckFlavors(nil): %v", err)
	}
	if err := CheckFlavors([]Flavor{Krb5, Krb5p}); err != nil {
		t.Fatalf("CheckFlavors(krb5,krb5p): %v", err)
	}
	for _, sec := range [][]Flavor{{"krb6"}, {""}, {Krb5, Krb5}, {"tls"}} {
		if err := CheckFlavors(sec); err == nil {
			t.Fatalf("CheckFlavors(%v) accepted it", sec)
		}
	}
}

// TestRuleJSONKeepsSecurityWithUnknownMember checks that a rule decoded with a
// member this version does not know is encoded with its sec and xprtsec.
func TestRuleJSONKeepsSecurityWithUnknownMember(t *testing.T) {
	const reply = `{"accessType":"rw","clients":["*"],"sec":["krb5p"],"suid":"all","xprtsec":"tls"}`
	var rule Rule
	if err := json.Unmarshal([]byte(reply), &rule); err != nil {
		t.Fatal(err)
	}
	out, err := json.Marshal(rule)
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != reply {
		t.Fatalf("Marshal = %s, want %s", out, reply)
	}
}

// TestRulesAllCopiesSec checks that All returns rules whose Sec a caller may
// change without changing the Rules.
func TestRulesAllCopiesSec(t *testing.T) {
	rules, err := NewRules([]Rule{{Clients: mustClients(t, "*"), Access: RW, Sec: []Flavor{Krb5p}}})
	if err != nil {
		t.Fatal(err)
	}
	rules.All()[0].Sec[0] = Sys
	if got := rules.All()[0].Sec[0]; got != Krb5p {
		t.Fatalf("All()[0].Sec[0] = %q after a caller changed its copy, want krb5p", got)
	}
}
