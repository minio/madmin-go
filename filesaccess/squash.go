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
)

// Squash says which users of the clients a rule matches act as the export's
// anonymous user, spelled as the squash of an export is. SquashRoot,
// SquashNone and SquashAll are the values this version knows; a rule decoded
// from a reply keeps any other value as it was sent, as it does an Access.
type Squash string

// The squash modes a rule can set.
const (
	// SquashRoot maps root.
	SquashRoot Squash = "root"

	// SquashNone maps no one, so root on the client is root on the export.
	SquashNone Squash = "none"

	// SquashAll maps everyone.
	SquashAll Squash = "all"
)

// squashPrefix begins the field of a rules file that sets a rule's squash.
const squashPrefix = "squash="

// String returns the squash mode as it is written.
func (s Squash) String() string { return string(s) }

// Known reports whether s is SquashRoot, SquashNone or SquashAll.
func (s Squash) Known() bool {
	switch s {
	case SquashRoot, SquashNone, SquashAll:
		return true
	}
	return false
}

// ParseSquash reads a squash mode. Only the lower-case spellings are accepted.
func ParseSquash(s string) (Squash, error) {
	if q := Squash(s); q.Known() {
		return q, nil
	}
	return "", fmt.Errorf("%q is not a squash mode; want root, none or all", s)
}

// checkSquash refuses a squash on a rule whose clients get no access.
func checkSquash(a Access, s Squash) error {
	if a == None && s != "" {
		return errors.New("a rule with access none takes no squash, since its clients cannot mount the export")
	}
	return nil
}
