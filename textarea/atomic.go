package textarea

import "sort"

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
// provider receives the current lines and returns the ranges of that text, so
// a range always describes live content. It runs once per vim key press. Pass
// nil to clear it and restore plain vim behaviour.
func (m *Model) SetAtomicRanges(fn func(lines []string) []AtomicRange) {
	m.atomicProvider = fn
	m.vim.atoms = m.atomicRanges()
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

// refreshAtoms re-derives the ranges after the value or cursor moved.
func (m *Model) refreshAtoms() {
	if m.atomicProvider == nil {
		return
	}
	m.vim.atoms = m.atomicRanges()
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

// snapCursorOutOfAtom moves the cursor out of a range's interior. A forward
// motion continues past the unit; a backward one stops before it.
func (m *Model) snapCursorOutOfAtom(forward bool) {
	a, ok := m.atomStrictlyInside(m.row, m.col)
	if !ok {
		return
	}
	if forward {
		m.row, m.col = a.EndLine, a.EndCol
		m.SetCursorColumn(min(m.col, len(m.value[m.row])))
		return
	}
	m.row = a.StartLine
	m.SetCursorColumn(a.StartCol)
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
