package annotators

// refTable holds hundreds of thousands of aircraft records in little memory: one
// block of text, and two sorted lists of numbers that point into it.

import (
	"bytes"
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
)

type RefTable struct {
	// Records, each REGISTRATION SEP FIELD SEP FIELD ... NEWLINE.
	data []byte
	// Where each record starts, sorted by ICAO address.
	byHex []refEntry
	// Indexes into byHex of the records with a registration, sorted by it.
	byReg []uint32
}

type refEntry struct{ hex, offset uint32 }

const refSeparator = "\x1f"

var refClean = strings.NewReplacer(refSeparator, " ", "\n", " ", "\r", " ")

// Add appends a record. hex is 0 for an aircraft without an address.
func (t *RefTable) Add(hex uint32, registration string, fields ...string) {
	t.byHex = append(t.byHex, refEntry{hex, uint32(len(t.data))}) //nolint:gosec // a table is far under 4 GiB, as its source is bounded
	t.data = append(t.data, refClean.Replace(registration)...)
	for _, field := range fields {
		t.data = append(t.data, refSeparator...)
		t.data = append(t.data, refClean.Replace(field)...)
	}
	t.data = append(t.data, '\n')
}

func (t *RefTable) record(e refEntry) []byte {
	rest := t.data[e.offset:]
	return rest[:bytes.IndexByte(rest, '\n')]
}

func (t *RefTable) registration(i uint32) []byte {
	r := t.record(t.byHex[i])
	if end := bytes.Index(r, []byte(refSeparator)); end >= 0 {
		return r[:end]
	}
	return r
}

// compareRegistration orders registrations as NormalizeAircraftRegistration
// reads them: without dots, spaces and hyphens, whatever their case.
func compareRegistration(a, b []byte) int {
	for {
		var x, y byte
		x, a = nextLetter(a)
		y, b = nextLetter(b)
		if x != y || x == 0 {
			return cmp.Compare(x, y)
		}
	}
}

// nextLetter is the next byte of a registration that counts, 0 at its end.
func nextLetter(b []byte) (byte, []byte) {
	for len(b) > 0 {
		c := b[0]
		b = b[1:]
		switch {
		case c == '.' || c == ' ' || c == '-':
			continue
		case c >= 'A' && c <= 'Z':
			c += 'a' - 'A'
		}
		return c, b
	}
	return 0, nil
}

// addressed counts the aircraft with an ICAO address.
func (t *RefTable) addressed() (n int) {
	for _, e := range t.byHex {
		if e.hex != 0 {
			n++
		}
	}
	return n
}

func (t *RefTable) Size() int { return t.addressed() }

// Index sorts the table, after the last add.
func (t *RefTable) Index() {
	slices.SortStableFunc(t.byHex, func(a, b refEntry) int { return cmp.Compare(a.hex, b.hex) })
	t.byReg = t.byReg[:0]
	for i := range uint32(len(t.byHex)) { //nolint:gosec // as above
		if len(t.registration(i)) > 0 {
			t.byReg = append(t.byReg, i)
		}
	}
	slices.SortStableFunc(t.byReg, func(a, b uint32) int { return compareRegistration(t.registration(a), t.registration(b)) })
}

func (t *RefTable) fields(i uint32) []string {
	return strings.Split(string(t.record(t.byHex[i])), refSeparator)
}

// Find returns the fields, the registration first, of the aircraft with the
// ICAO address, or else with the registration, and its address. Either may be
// empty.
func (t *RefTable) Find(icao, registration string) (fields []string, hex uint32) {
	if n := hexNumber(icao); n != 0 {
		i, ok := slices.BinarySearchFunc(t.byHex, n, func(e refEntry, n uint32) int { return cmp.Compare(e.hex, n) })
		if ok {
			return t.fields(uint32(i)), n //nolint:gosec // as above
		}
	}
	key := []byte(registration)
	if first, _ := nextLetter(key); first == 0 {
		return nil, 0
	}
	i, ok := slices.BinarySearchFunc(t.byReg, key, func(e uint32, key []byte) int { return compareRegistration(t.registration(e), key) })
	if !ok {
		return nil, 0
	}
	return t.fields(t.byReg[i]), t.byHex[t.byReg[i]].hex
}

// icaoFromNumber writes an address back, "" for none.
func icaoFromNumber(n uint32) string {
	if n == 0 {
		return ""
	}
	return fmt.Sprintf("%06X", n)
}

// hexNumber is an ICAO address as a number, 0 if it is not one.
func hexNumber(icao string) uint32 {
	var n uint32
	if icao = core.ICAOAddress(icao); icao == "" {
		return 0
	}
	for _, c := range []byte(icao) {
		n <<= 4
		if c <= '9' {
			n |= uint32(c - '0')
		} else {
			n |= uint32(c - 'A' + 10)
		}
	}
	return n
}
