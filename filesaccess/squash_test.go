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

// squashRules is a rule list that uses every squash mode, with and without
// security.
func squashRules(t *testing.T) []Rule {
	t.Helper()
	return []Rule{
		{Clients: mustClients(t, "10.1.0.10"), Access: RW, Squash: SquashNone},
		{Clients: mustClients(t, "10.1.0.0/16"), Access: RW, Sec: []Flavor{Krb5p}, XprtSec: TLS, Squash: SquashRoot},
		{Clients: mustClients(t, "10.9.9.9"), Access: None},
		{Clients: mustClients(t, "@contractors"), Access: RO, Sec: []Flavor{Krb5}},
		{Clients: mustClients(t, "*"), Access: RO, Squash: SquashAll},
	}
}

func TestSquashRulesFile(t *testing.T) {
	const file = "10.1.0.10       rw                   squash=none\n" +
		"10.1.0.0/16     rw      krb5p,tls    squash=root\n" +
		"10.9.9.9        none\n" +
		"@contractors    ro      krb5\n" +
		"*               ro                   squash=all\n"
	rules, err := Parse(strings.NewReader(file), "rules.txt")
	if err != nil {
		t.Fatal(err)
	}
	if want := squashRules(t); !slices.EqualFunc(rules.All(), want, Rule.Equal) {
		t.Fatalf("Parse = %v, want %v", rules.All(), want)
	}

	var b bytes.Buffer
	if err := Format(&b, "", rules.All()); err != nil {
		t.Fatal(err)
	}
	if b.String() != file {
		t.Fatalf("Format =\n%s\nwant:\n%s", b.String(), file)
	}
	back, err := Parse(&b, "formatted")
	if err != nil {
		t.Fatalf("Parse(Format) = %v", err)
	}
	if !slices.EqualFunc(back.All(), rules.All(), Rule.Equal) {
		t.Fatalf("Parse(Format) = %v, want %v", back.All(), rules.All())
	}
}

// TestFormatSquashWithoutSecurity checks that a list with no security has no
// empty SECURITY column.
func TestFormatSquashWithoutSecurity(t *testing.T) {
	var b bytes.Buffer
	if err := Format(&b, "", []Rule{
		{Clients: mustClients(t, "10.1.0.10"), Access: RW, Squash: SquashNone},
		{Clients: mustClients(t, "*"), Access: RW},
	}); err != nil {
		t.Fatal(err)
	}
	const want = "10.1.0.10    rw    squash=none\n*            rw\n"
	if b.String() != want {
		t.Fatalf("Format =\n%s\nwant:\n%s", b.String(), want)
	}
}

func TestParseSquashErrors(t *testing.T) {
	const file = "a.example.com    rw    squash=nobody\n" + // 1
		"b.example.com    rw    squash=\n" + // 2
		"c.example.com    rw    squash=ALL\n" + // 3
		"d.example.com    none    squash=all\n" + // 4
		"e.example.com    rw    squash=root    krb5\n" + // 5
		"f.example.com    squash=root\n" + // 6
		"g.example.com, h.example.com    rw    squash=root\n" + // 7
		"i.example.com    rw    sys extra    squash=root\n" // 8
	_, err := Parse(strings.NewReader(file), "rules.txt")
	var errs LineErrors
	if !errors.As(err, &errs) {
		t.Fatalf("Parse error = %v (%T), want LineErrors", err, err)
	}
	want := []string{
		`rules.txt:1: "nobody" is not a squash mode; want root, none or all`,
		`rules.txt:2: "" is not a squash mode; want root, none or all`,
		`rules.txt:3: "ALL" is not a squash mode; want root, none or all`,
		`rules.txt:4: a rule with access none takes no squash, since its clients cannot mount the export`,
		`rules.txt:5: want CLIENTS then ACCESS, and optionally SECURITY and squash=MODE; found 4 fields (client specifications, and SECURITY words, are joined by commas, with no spaces, and squash=MODE comes last)`,
		`rules.txt:6: want CLIENTS then ACCESS, and optionally SECURITY and squash=MODE; found no ACCESS before "squash=root"`,
		`rules.txt:7: want CLIENTS then ACCESS, and optionally SECURITY and squash=MODE; found 4 fields with ACCESS third (client specifications are joined by commas, with no spaces)`,
		`rules.txt:8: want CLIENTS then ACCESS, and optionally SECURITY and squash=MODE; found 5 fields (client specifications, and SECURITY words, are joined by commas, with no spaces, and squash=MODE comes last)`,
	}
	if got := strings.Split(err.Error(), "\n"); !slices.Equal(got, want) {
		t.Fatalf("Parse errors:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestRulesJSONSquash(t *testing.T) {
	const body = `[{"clients":["10.1.0.10"],"accessType":"rw","squash":"none"},` +
		`{"clients":["10.1.0.0/16"],"accessType":"rw","sec":["krb5p"],"xprtsec":"tls","squash":"root"},` +
		`{"clients":["10.9.9.9"],"accessType":"none"},` +
		`{"clients":["@contractors"],"accessType":"ro","sec":["krb5"]},` +
		`{"clients":["*"],"accessType":"ro","squash":"all"}]`
	var rules Rules
	if err := json.Unmarshal([]byte(body), &rules); err != nil {
		t.Fatal(err)
	}
	if want := squashRules(t); !slices.EqualFunc(rules.All(), want, Rule.Equal) {
		t.Fatalf("Unmarshal = %v, want %v", rules.All(), want)
	}
	out, err := json.Marshal(rules)
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != body {
		t.Fatalf("Marshal =\n%s\nwant:\n%s", out, body)
	}
}

func TestRulesJSONSquashErrors(t *testing.T) {
	for _, tc := range []struct{ body, want string }{
		{`[{"clients":["*"],"accessType":"rw","squash":"nobody"}]`, `rule 1: "nobody" is not a squash mode; want root, none or all`},
		{`[{"clients":["*"],"accessType":"rw","squash":""}]`, `rule 1: a rule's squash is a non-empty string`},
		{`[{"clients":["*"],"accessType":"rw","squash":null}]`, `rule 1: a rule's squash is a non-empty string`},
		{`[{"clients":["*"],"accessType":"rw","squash":true}]`, `rule 1: a rule's squash is a non-empty string`},
		{`[{"clients":["*"],"accessType":"none","squash":"root"}]`, `rule 1: a rule with access none takes no squash`},
	} {
		var rules Rules
		err := json.Unmarshal([]byte(tc.body), &rules)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("Unmarshal(%s) = %v, want an error containing %q", tc.body, err, tc.want)
		}
	}
}

// TestRuleJSONKeepsUnknownSquash checks that a reply's squash mode this
// version does not know survives a decode and an encode, with and without a
// member it does not know either, and that Format refuses to print it.
func TestRuleJSONKeepsUnknownSquash(t *testing.T) {
	for _, reply := range []string{
		`{"clients":["*"],"accessType":"rw","squash":"groups"}`,
		`{"accessType":"rw","clients":["*"],"squash":"groups","suid":"all"}`,
	} {
		var rule Rule
		if err := json.Unmarshal([]byte(reply), &rule); err != nil {
			t.Fatal(err)
		}
		if rule.Squash != "groups" || rule.Squash.Known() {
			t.Fatalf("decoded Squash %q, Known %v", rule.Squash, rule.Squash.Known())
		}
		rules, err := NewRules([]Rule{rule})
		if err != nil {
			t.Fatalf("NewRules = %v", err)
		}
		out, err := json.Marshal(rules.All()[0])
		if err != nil {
			t.Fatal(err)
		}
		if string(out) != reply {
			t.Fatalf("Marshal = %s, want %s", out, reply)
		}
		var b bytes.Buffer
		if err := Format(&b, "", []Rule{rule}); err == nil || b.Len() != 0 {
			t.Fatalf("Format = %q, %v, want an error and nothing written", b.String(), err)
		}
	}
}

// TestSquashWithAccessNoneRefused checks that a reply's rule with both is
// refused as it is read, as every write of it would be.
func TestSquashWithAccessNoneRefused(t *testing.T) {
	var rule Rule
	if err := json.Unmarshal([]byte(`{"clients":["*"],"accessType":"none","squash":"root"}`), &rule); err == nil {
		t.Fatal("a rule with access none and a squash decoded")
	}
	if _, err := NewRules([]Rule{{Clients: mustClients(t, "*"), Access: None, Squash: SquashRoot}}); err == nil {
		t.Fatal("NewRules accepted a squash with access none")
	}
}

func TestRuleEqualSquash(t *testing.T) {
	base := Rule{Clients: mustClients(t, "*"), Access: RW, Squash: SquashRoot}
	for _, squash := range []Squash{"", SquashNone, SquashAll} {
		if base.Equal(Rule{Clients: base.Clients, Access: RW, Squash: squash}) {
			t.Errorf("a rule with squash %q equals one with %q", squash, base.Squash)
		}
	}
	if !base.Equal(cloneRules([]Rule{base})[0]) {
		t.Error("a rule is not Equal to its clone")
	}
}
