package textarea

import (
	"slices"
	"sort"
	"unicode"
)

// AtomicRange is a half-open, end-exclusive rune range that vim treats as one
// unit. Motions never rest inside a range, and an operator that touches any
// rune of a range acts on the whole range. Coordinates are rune indices into
// the value, the same space the cursor uses. The host declares what a range
// means; the textarea only knows that it is indivisible.
type AtomicRange struct {
	StartLine int
	StartCol  int
	EndLine   int
	EndCol    int
}

// SetAtomicRanges registers a provider for the atomic ranges of the value. The
// provider receives the current lines and returns the ranges of that text, so a
// range always describes live content. It runs when the text changes, not on
// every key. Pass nil to clear it and restore plain vim behaviour.
//
// The ranges are cached by the text they describe, so installing a provider
// again does not make it run: a host that hands the provider back on every key
// press pays nothing. A provider whose answer changes for the same text must be
// installed together with a call to RefreshAtomicRanges.
func (m *Model) SetAtomicRanges(fn func(lines []string) []AtomicRange) {
	m.atomicProvider = fn
	m.refreshAtoms()
}

// RefreshAtomicRanges discards the cached ranges and asks the provider again.
// A host calls it when its provider would report different ranges for the same
// text, which SetAtomicRanges cannot detect on its own.
func (m *Model) RefreshAtomicRanges() {
	m.vim.atoms = nil
	m.vim.atomVersion = 0
	m.refreshAtoms()
}

// contentVersion is a cheap fingerprint of the value. It is derived from the
// text rather than bumped by hand, so it cannot go stale: no mutation site has
// to remember to bump it.
func (m *Model) contentVersion() uint64 {
	const offset64, prime64 = 14695981039346656037, 1099511628211
	h := uint64(offset64)
	for _, row := range m.value {
		for _, r := range row {
			h = (h ^ uint64(r)) * prime64
		}
		h = (h ^ '\n') * prime64
	}
	return h
}

// posLess reports whether (al, ac) sorts before (bl, bc).
func posLess(al, ac, bl, bc int) bool {
	return al < bl || (al == bl && ac < bc)
}

// posLessOrEqual reports whether (al, ac) sorts at or before (bl, bc).
func posLessOrEqual(al, ac, bl, bc int) bool {
	return al < bl || (al == bl && ac <= bc)
}

// atomicRanges derives the live ranges from the provider, drops the ones that
// cannot address the value, and sorts them by start position.
func (m *Model) atomicRanges() []AtomicRange {
	if m.atomicProvider == nil || len(m.value) == 0 {
		return nil
	}
	lines := make([]string, len(m.value))
	for i, row := range m.value {
		lines[i] = string(row)
	}
	declared := m.atomicProvider(lines)
	if len(declared) == 0 {
		return nil
	}
	out := make([]AtomicRange, 0, len(declared))
	for _, a := range declared {
		if m.validRange(a) {
			out = append(out, a)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return posLess(out[i].StartLine, out[i].StartCol, out[j].StartLine, out[j].StartCol)
	})
	return out
}

// refreshAtoms re-derives the ranges when the text has changed since they were
// last derived. The text cannot change without bumping its version, so a run of
// cursor-only keys costs one map lookup rather than a full provider call.
func (m *Model) refreshAtoms() {
	if m.atomicProvider == nil {
		m.vim.atoms = nil
		m.vim.atomVersion = m.contentVersion()
		return
	}
	if v := m.contentVersion(); v == m.vim.atomVersion {
		return
	} else {
		m.vim.atoms = m.atomicRanges()
		m.vim.atomVersion = v
	}
}

// validRange reports whether a addresses existing text and is non-empty.
func (m *Model) validRange(a AtomicRange) bool {
	if a.StartLine < 0 || a.StartLine >= len(m.value) {
		return false
	}
	if a.EndLine < a.StartLine || a.EndLine >= len(m.value) {
		return false
	}
	if a.StartCol < 0 || a.StartCol > len(m.value[a.StartLine]) {
		return false
	}
	if a.EndCol < 0 || a.EndCol > len(m.value[a.EndLine]) {
		return false
	}
	return posLess(a.StartLine, a.StartCol, a.EndLine, a.EndCol)
}

// atomAtStart returns the range that begins exactly at (row, col), if any.
func (m *Model) atomAtStart(row, col int) (AtomicRange, bool) {
	for _, a := range m.vim.atoms {
		if a.StartLine == row && a.StartCol == col {
			return a, true
		}
	}
	return AtomicRange{}, false
}

// atomHoldingRune returns the range that owns the rune at (row, col), if any.
func (m *Model) atomHoldingRune(row, col int) (AtomicRange, bool) {
	for _, a := range m.vim.atoms {
		if posLessOrEqual(a.StartLine, a.StartCol, row, col) && posLess(row, col, a.EndLine, a.EndCol) {
			return a, true
		}
	}
	return AtomicRange{}, false
}

// atomStrictlyInside returns the range whose interior holds (row, col), if any.
// A position at a range's start or end is not interior.
func (m *Model) atomStrictlyInside(row, col int) (AtomicRange, bool) {
	for _, a := range m.vim.atoms {
		if posLess(a.StartLine, a.StartCol, row, col) && posLess(row, col, a.EndLine, a.EndCol) {
			return a, true
		}
	}
	return AtomicRange{}, false
}

// enforceCursorOutsideAtoms is the single place the "the cursor never rests
// inside an atomic range" invariant is applied. It snaps to the start of the
// range that holds the cursor, and does nothing when the cursor is already at a
// range boundary or outside every range.
func (m *Model) enforceCursorOutsideAtoms() {
	if m.atomicProvider == nil {
		return
	}
	// The ranges are computed here when they are first needed, so a host that
	// sets the cursor before any key press still snaps. Without this the cache
	// is empty at that point and the marker is unprotected.
	m.refreshAtoms()
	if len(m.vim.atoms) == 0 {
		return
	}
	m.row = clamp(m.row, 0, len(m.value)-1)
	a, ok := m.atomStrictlyInside(m.row, m.col)
	if !ok {
		return
	}
	m.row = a.StartLine
	m.col = a.StartCol
}

// prevRunePos returns the position of the rune before (row, col).
func (m *Model) prevRunePos(row, col int) (int, int, bool) {
	if col > 0 {
		return row, col - 1, true
	}
	if row > 0 {
		return row - 1, len(m.value[row-1]) - 1, true
	}
	return 0, 0, false
}

// expandRangeToAtoms widens an end-exclusive range so it covers every range it
// touches either whole or not at all.
func (m *Model) expandRangeToAtoms(r1, c1, r2, c2 int) (int, int, int, int) {
	if len(m.vim.atoms) == 0 {
		return r1, c1, r2, c2
	}
	for {
		a, ok := m.atomHoldingRune(r1, c1)
		if !ok || (a.StartLine == r1 && a.StartCol == c1) {
			break
		}
		r1, c1 = a.StartLine, a.StartCol
	}
	for {
		row, col, ok := m.prevRunePos(r2, c2)
		if !ok {
			break
		}
		a, ok := m.atomHoldingRune(row, col)
		if !ok || !posLess(r2, c2, a.EndLine, a.EndCol) {
			break
		}
		r2, c2 = a.EndLine, a.EndCol
	}
	return r1, c1, r2, c2
}

// stepLeftUnit moves the cursor one unit left, where an atomic range counts as
// one unit.
func (m *Model) stepLeftUnit() {
	col := m.col - 1
	if a, ok := m.atomHoldingRune(m.row, col); ok {
		col = a.StartCol
	}
	m.SetCursorColumn(col)
}

// advanceUnit moves the cursor one unit right inside the current line. It
// returns false when the cursor cannot move, which the word motions read as
// "the line is exhausted". An atomic range counts as one unit.
func (m *Model) advanceUnit() bool {
	if a, ok := m.atomAtStart(m.row, m.col); ok {
		if a.EndCol >= len(m.value[m.row]) {
			return false
		}
		m.SetCursorColumn(a.EndCol)
		return true
	}
	if m.col >= len(m.value[m.row]) {
		return false
	}
	m.SetCursorColumn(m.col + 1)
	return true
}

// unitClass returns the vim word class of the unit at the cursor. An atomic
// range is classified by its first rune, so a range is one unit of one class.
func (m *Model) unitClass(classFn func(rune) int) int {
	if a, ok := m.atomAtStart(m.row, m.col); ok {
		return classFn(m.value[a.StartLine][a.StartCol])
	}
	line := m.value[m.row]
	if m.col >= len(line) {
		return 0
	}
	return classFn(line[m.col])
}

// insideAtom reports whether (row, col) is a rune of an atomic range.
func (m *Model) insideAtom(row, col int) bool {
	_, ok := m.atomHoldingRune(row, col)
	return ok
}

// vimTakeUnitForward reports the text of the unit at the cursor and deletes it,
// where an atomic range counts as one unit. A counted delete calls it once per
// unit, so it re-derives the ranges first: the previous call mutated the value.
func (m *Model) vimTakeUnitForward() (string, bool) {
	m.refreshAtoms()
	line := m.value[m.row]
	if m.col >= len(line) {
		return "", false
	}
	if a, ok := m.atomAtStart(m.row, m.col); ok {
		text := m.vimRangeText(a.StartLine, a.StartCol, a.EndLine, a.EndCol)
		m.vimDeleteRange(a.StartLine, a.StartCol, a.EndLine, a.EndCol)
		return text, true
	}
	r := line[m.col]
	m.vimDeleteCharUnderCursor()
	return string(r), true
}

// advanceRune moves the cursor one rune right inside the current line. It
// returns false at the end of the line. Unlike advanceUnit it ignores ranges;
// callers that need unit semantics follow it with leaveAtomForward.
func (m *Model) advanceRune() bool {
	if m.col >= len(m.value[m.row]) {
		return false
	}
	m.col++
	m.lastCharOffset = 0
	return true
}

// leaveAtomForward moves the cursor to the end of the atomic range that holds
// it, so a rune step never parks the cursor inside a unit.
func (m *Model) leaveAtomForward() {
	a, ok := m.atomStrictlyInside(m.row, m.col)
	if !ok {
		return
	}
	m.row = a.EndLine
	m.col = a.EndCol
}

// advanceInclusiveEnd extends an inclusive motion end by one rune, unless the
// cursor already sits at the exclusive end of an atomic range: an operator must
// not consume a rune beyond the unit.
func (m *Model) advanceInclusiveEnd() {
	for _, a := range m.vim.atoms {
		if a.EndLine == m.row && a.EndCol == m.col {
			return
		}
	}
	m.SetCursorColumn(m.col + 1)
}

// vimReplaceUnit replaces the unit under the cursor with r. A replace on an
// atomic range does nothing: replacing the range would destroy the text it
// stands for, so the range is left whole and the replace is dropped rather than
// substituted for one rune of it.
func (m *Model) vimReplaceUnit(r rune) bool {
	// A counted replace calls this once per unit, so the previous call's edit
	// must be reflected before this one looks a range up.
	m.refreshAtoms()
	if m.col >= len(m.value[m.row]) {
		return false
	}
	if _, ok := m.atomAtStart(m.row, m.col); ok {
		return true
	}
	m.vimReplaceCharUnderCursor(r)
	return true
}

// vimToggleCaseUnit flips the case of the unit under the cursor and advances
// past it. An atomic range is skipped: flipping its runes would change the text
// it stands for.
func (m *Model) vimToggleCaseUnit() {
	m.refreshAtoms()
	if a, ok := m.atomAtStart(m.row, m.col); ok {
		m.row, m.col = a.EndLine, a.EndCol
		return
	}
	m.vimToggleCaseUnderCursor()
}

// caseRange applies transform to the runes of a range, skipping every rune that
// belongs to an atomic range. A case operator changes the text around an atom
// and leaves the atom itself alone, so the marker text stays as the host wrote
// it.
func (m *Model) caseRange(r1, c1, r2, c2 int, transform func(rune) rune) {
	for r := r1; r <= r2; r++ {
		if r >= len(m.value) {
			return
		}
		line := m.value[r]
		start := 0
		end := len(line)
		if r == r1 {
			start = c1
		}
		if r == r2 {
			end = c2
		}
		for i := start; i < end && i < len(line); i++ {
			if m.insideAtom(r, i) {
				continue
			}
			line[i] = transform(line[i])
		}
	}
}

// swapRuneCase flips the case of r and leaves other runes as they are.
func swapRuneCase(r rune) rune {
	switch {
	case unicode.IsUpper(r):
		return unicode.ToLower(r)
	case unicode.IsLower(r):
		return unicode.ToUpper(r)
	}
	return r
}

// replaceRangeWith replaces the given range with text and parks the cursor on
// it. It is the single place an atomic range is rewritten in place.
func (m *Model) replaceRangeWith(a AtomicRange, text []rune) {
	head := append([]rune{}, m.value[a.StartLine][:a.StartCol]...)
	tail := append([]rune{}, m.value[a.EndLine][a.EndCol:]...)
	m.value[a.StartLine] = slices.Concat(head, text, tail)
	m.value = slices.Delete(m.value, a.StartLine+1, a.EndLine+1)
	m.row, m.col = a.StartLine, a.StartCol
}
