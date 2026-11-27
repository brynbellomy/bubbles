package textarea

import (
	"strings"
	"testing"
	"time"
)

// bracketSpans reports each "[[...]]" run on a line as one atomic range. It
// stands in for a host's own notion of an indivisible unit.
func bracketSpans(lines []string) []AtomicRange {
	var out []AtomicRange
	for i, line := range lines {
		r := []rune(line)
		for j := 0; j < len(r); j++ {
			if r[j] != '[' || j+1 >= len(r) || r[j+1] != '[' {
				continue
			}
			for k := j + 2; k+1 < len(r); k++ {
				if r[k] == ']' && r[k+1] == ']' {
					out = append(out, AtomicRange{StartLine: i, StartCol: j, EndLine: i, EndCol: k + 2})
					j = k + 1
					break
				}
			}
		}
	}
	return out
}

// atomHarness is a vim-enabled textarea whose "[[...]]" runs are atomic, plus
// the register writes observed through SetOnYank.
func newAtomHarness(t *testing.T, value string, row, col int) (Model, *[]string) {
	t.Helper()
	m := vimSetup(t)
	m.SetValue(value)
	m.row = row
	m.SetCursorColumn(col)
	yanks := new([]string)
	m.SetOnYank(func(text string, _ bool) { *yanks = append(*yanks, text) })
	m.SetAtomicRanges(bracketSpans)
	return m, yanks
}

func atomKeys(m Model, keys string) Model {
	for _, r := range keys {
		m, _ = m.Update(keyPress(r))
	}
	return m
}

// TestAtomic_MotionsTreatRangeAsOneUnit covers the bare motions that meet an
// atomic range. The value is "pre [[P1]] post", so the range spans cols 4..10.
func TestAtomic_MotionsTreatRangeAsOneUnit(t *testing.T) {
	cases := []struct {
		name    string
		keys    string
		col     int
		wantCol int
		wantRow int
	}{
		{"l steps over the whole range", "l", 4, 10, 0},
		{"h steps back over the whole range", "h", 10, 4, 0},
		{"w from the range start stops after it", "w", 4, 11, 0},
		{"b from after the range stops at its start", "b", 11, 4, 0},
		{"e from the range start lands on its end", "e", 4, 10, 0},
		{"$ lands on the range start when it ends the line", "$", 0, 4, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			value := "pre [[P1]] post"
			if tc.keys == "$" {
				value = "pre [[P1]]"
			}
			m, _ := newAtomHarness(t, value, 0, tc.col)
			m = atomKeys(m, tc.keys)
			if m.Line() != tc.wantRow || m.Column() != tc.wantCol {
				t.Fatalf("cursor: got (%d,%d) want (%d,%d)", m.Line(), m.Column(), tc.wantRow, tc.wantCol)
			}
			if got := m.Value(); got != value {
				t.Fatalf("motion changed the value: %q", got)
			}
		})
	}
}

// TestAtomic_CursorNeverRestsInsideRange covers movements that would otherwise
// park the cursor on a rune the host declared indivisible.
func TestAtomic_CursorNeverRestsInsideRange(t *testing.T) {
	cases := []struct{ name, value, keys string }{
		{"f onto a target inside the range", "ab [[P1]] cd", "f1"},
		{"t onto the char before the range end", "ab [[P1]] cd", "t]"},
		{"w landing inside the range", "ab [[P1]]cd", "w"},
		{"$ on a line whose tail is a range", "x [[P1]]", "$"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m, _ := newAtomHarness(t, tc.value, 0, 0)
			m = atomKeys(m, tc.keys)
			for _, a := range bracketSpans([]string{tc.value}) {
				col := m.Column()
				if m.Line() == a.StartLine && col > a.StartCol && col < a.EndCol {
					t.Fatalf("cursor rested inside the range at col %d (range %d..%d)", col, a.StartCol, a.EndCol)
				}
			}
		})
	}
}

// TestAtomic_DeleteAndChangeActOnWholeRange covers d and c over every motion
// and text object that can meet a range.
func TestAtomic_DeleteAndChangeActOnWholeRange(t *testing.T) {
	const value = "pre [[P1]] post"
	cases := []struct {
		name    string
		keys    string
		col     int
		want    string
		wantCol int
		yank    string
	}{
		{"dw at the range start", "dw", 4, "pre post", 4, "[[P1]] "},
		{"de at the range start", "de", 4, "pre  post", 4, "[[P1]]"},
		{"d$ from the range start", "d$", 4, "pre ", 3, "[[P1]] post"},
		{"dl at the range start", "dl", 4, "pre  post", 4, "[[P1]]"},
		{"dh at the range end", "dh", 10, "pre  post", 4, "[[P1]]"},
		{"di[ inside the range start", "di[", 4, "pre  post", 4, "[[P1]]"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m, yanks := newAtomHarness(t, value, 0, tc.col)
			m = atomKeys(m, tc.keys)
			if got := m.Value(); got != tc.want {
				t.Fatalf("value: got %q want %q", got, tc.want)
			}
			if len(*yanks) != 1 || (*yanks)[0] != tc.yank {
				t.Fatalf("yank: got %q want [%q]", *yanks, tc.yank)
			}
			if m.Line() != 0 || m.Column() != tc.wantCol {
				t.Fatalf("cursor: got (%d,%d) want (0,%d)", m.Line(), m.Column(), tc.wantCol)
			}
		})
	}
}

// TestAtomic_ChangeEntersInsertWithWholeRange covers c over a range.
func TestAtomic_ChangeEntersInsertWithWholeRange(t *testing.T) {
	m, yanks := newAtomHarness(t, "pre [[P1]] post", 0, 4)
	m = atomKeys(m, "cw")
	if got := m.Value(); got != "pre post" {
		t.Fatalf("value: got %q want %q", got, "pre post")
	}
	if len(*yanks) != 1 || (*yanks)[0] != "[[P1]] " {
		t.Fatalf("yank: got %q want [[[P1]] ]", *yanks)
	}
	if m.VimMode() != ModeInsert {
		t.Fatalf("change should enter Insert, got %v", m.VimMode())
	}
}

// TestAtomic_XDeletesWholeRanges covers the character deletes, which take no
// motion.
func TestAtomic_XDeletesWholeRanges(t *testing.T) {
	t.Run("x at the range start", func(t *testing.T) {
		m, yanks := newAtomHarness(t, "pre [[P1]] post", 0, 4)
		m = atomKeys(m, "x")
		if got := m.Value(); got != "pre  post" {
			t.Fatalf("value: got %q want %q", got, "pre  post")
		}
		if len(*yanks) != 1 || (*yanks)[0] != "[[P1]]" {
			t.Fatalf("yank: got %q want [[[P1]]]", *yanks)
		}
	})
	t.Run("X at the range end", func(t *testing.T) {
		m, yanks := newAtomHarness(t, "pre [[P1]] post", 0, 10)
		m = atomKeys(m, "X")
		if got := m.Value(); got != "pre  post" {
			t.Fatalf("value: got %q want %q", got, "pre  post")
		}
		if len(*yanks) != 1 || (*yanks)[0] != "[[P1]]" {
			t.Fatalf("yank: got %q want [[[P1]]]", *yanks)
		}
	})
	t.Run("2x takes a range and the next char", func(t *testing.T) {
		m, yanks := newAtomHarness(t, "[[A]]xy", 0, 0)
		m = atomKeys(m, "2x")
		if got := m.Value(); got != "y" {
			t.Fatalf("value: got %q want %q", got, "y")
		}
		if len(*yanks) != 1 || (*yanks)[0] != "[[A]]x" {
			t.Fatalf("yank: got %q want [[[A]]x]", *yanks)
		}
	})
}

// TestAtomic_VisualSelectionExpandsToWholeRanges covers a char-wise visual
// selection that starts or ends inside a range.
func TestAtomic_VisualSelectionExpandsToWholeRanges(t *testing.T) {
	cases := []struct {
		name    string
		keys    string
		col     int
		value   string
		yank    string
		after   string
		endMode VimMode
	}{
		{"yank from a cursor placed inside the range", "vy", 5, "pre [[P1]] post", "[[P1]]", "pre [[P1]] post", ModeNormal},
		{"delete from a cursor placed inside the range", "vd", 5, "pre [[P1]] post", "[[P1]]", "pre  post", ModeNormal},
		{"change from a cursor placed inside the range", "vc", 5, "pre [[P1]] post", "[[P1]]", "pre  post", ModeInsert},
		{"l from the range start selects the range plus one unit", "vly", 4, "pre [[P1]] post", "[[P1]] ", "pre [[P1]] post", ModeNormal},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m, yanks := newAtomHarness(t, tc.value, 0, tc.col)
			m = atomKeys(m, tc.keys)
			if len(*yanks) != 1 || (*yanks)[0] != tc.yank {
				t.Fatalf("yank: got %q want [%q]", *yanks, tc.yank)
			}
			if got := m.Value(); got != tc.after {
				t.Fatalf("value: got %q want %q", got, tc.after)
			}
			if m.VimMode() != tc.endMode {
				t.Fatalf("mode: got %v want %v", m.VimMode(), tc.endMode)
			}
		})
	}
}

// TestAtomic_LinewiseOperationsUnaffected covers row-wise commands, which take
// whole lines and cannot split a single-line range.
func TestAtomic_LinewiseOperationsUnaffected(t *testing.T) {
	m, yanks := newAtomHarness(t, "[[P1]]\nsecond", 0, 2)
	m = atomKeys(m, "dd")
	if got := m.Value(); got != "second" {
		t.Fatalf("value: got %q want %q", got, "second")
	}
	if len(*yanks) != 1 || (*yanks)[0] != "[[P1]]\n" {
		t.Fatalf("yank: got %q want [[[P1]]\n]", *yanks)
	}
}

// TestAtomic_MultipleRangesAndPlainText covers two ranges on one line and text
// with no range at all.
func TestAtomic_MultipleRangesAndPlainText(t *testing.T) {
	t.Run("two adjacent ranges", func(t *testing.T) {
		m, yanks := newAtomHarness(t, "[[A]][[B]] tail", 0, 0)
		m = atomKeys(m, "dw")
		// Adjacent same-class units form one word run, as in vim.
		if got := m.Value(); got != "tail" {
			t.Fatalf("value: got %q want %q", got, "tail")
		}
		if len(*yanks) != 1 || (*yanks)[0] != "[[A]][[B]] " {
			t.Fatalf("yank: got %q want %q", *yanks, "[[A]][[B]] ")
		}
	})
	t.Run("plain text is untouched", func(t *testing.T) {
		m, yanks := newAtomHarness(t, "alpha beta", 0, 0)
		m = atomKeys(m, "dw")
		if got := m.Value(); got != "beta" {
			t.Fatalf("value: got %q want %q", got, "beta")
		}
		if len(*yanks) != 1 || (*yanks)[0] != "alpha " {
			t.Fatalf("yank: got %q want [alpha ]", *yanks)
		}
	})
	t.Run("provider sees live lines", func(t *testing.T) {
		m := vimSetup(t)
		m.SetValue("x")
		var seen []string
		m.SetAtomicRanges(func(lines []string) []AtomicRange {
			seen = append([]string(nil), lines...)
			return nil
		})
		m, _ = m.Update(keyPress('w'))
		if len(seen) != 1 || seen[0] != "x" {
			t.Fatalf("provider saw %q, want [\"x\"]", seen)
		}
	})
}

// TestAtomic_RangeProviderCleared covers SetAtomicRanges(nil), which restores
// plain vim behaviour.
func TestAtomic_RangeProviderCleared(t *testing.T) {
	m, yanks := newAtomHarness(t, "pre [[P1]] post", 0, 4)
	m.SetAtomicRanges(nil)
	m = atomKeys(m, "dw")
	if got := m.Value(); got != "pre P1]] post" {
		t.Fatalf("value: got %q want %q", got, "pre P1]] post")
	}
	if len(*yanks) != 1 || (*yanks)[0] != "[[" {
		t.Fatalf("yank: got %q want [[[", *yanks)
	}
}

// TestAtomic_InvalidRangesAreIgnored covers a provider that reports ranges it
// cannot address; they must not panic or change behaviour.
func TestAtomic_InvalidRangesAreIgnored(t *testing.T) {
	m := vimSetup(t)
	m.SetValue("abc")
	m.row, m.col = 0, 0
	m.SetAtomicRanges(func([]string) []AtomicRange {
		return []AtomicRange{
			{StartLine: 5, StartCol: 0, EndLine: 5, EndCol: 2},
			{StartLine: 0, StartCol: 2, EndLine: 0, EndCol: 1},
			{StartLine: 0, StartCol: 9, EndLine: 0, EndCol: 12},
			{StartLine: 0, StartCol: 2, EndLine: 0, EndCol: 2},
		}
	})
	m = atomKeys(m, "x")
	if got := m.Value(); got != "bc" {
		t.Fatalf("invalid ranges changed behaviour: got %q", got)
	}
}

// TestAtomic_MultiLineRange covers a range spanning a line break, as a host
// whose unit contains newlines would report.
func TestAtomic_MultiLineRange(t *testing.T) {
	m := vimSetup(t)
	m.SetValue("a\nZZZ\nb")
	m.SetAtomicRanges(func(lines []string) []AtomicRange {
		return []AtomicRange{{StartLine: 1, StartCol: 0, EndLine: 1, EndCol: len([]rune(lines[1]))}}
	})
	m.row, m.col = 1, 0
	m = atomKeys(m, "dd")
	if got := m.Value(); got != "a\nb" {
		t.Fatalf("value: got %q want %q", got, "a\nb")
	}
}

// TestAtomic_RangeProviderOrderIsIrrelevant covers a provider that reports
// ranges out of document order.
func TestAtomic_RangeProviderOrderIsIrrelevant(t *testing.T) {
	m := vimSetup(t)
	m.SetValue("[[B]] [[A]]")
	m.SetAtomicRanges(func(lines []string) []AtomicRange {
		rs := bracketSpans(lines)
		for i, j := 0, len(rs)-1; i < j; i, j = i+1, j-1 {
			rs[i], rs[j] = rs[j], rs[i]
		}
		return rs
	})
	m.row, m.col = 0, 0
	m = atomKeys(m, "dw")
	if got := m.Value(); got != "[[A]]" {
		t.Fatalf("value: got %q want %q", got, "[[A]]")
	}
}

// TestAtomic_YankLeavesRegisterWithWholeRange covers that a yank over a range
// reports every rune of it, never a fragment.
func TestAtomic_YankLeavesRegisterWithWholeRange(t *testing.T) {
	m, yanks := newAtomHarness(t, "pre [[P1]] post", 0, 4)
	m = atomKeys(m, "yl")
	if got := m.Value(); got != "pre [[P1]] post" {
		t.Fatalf("yank changed the value: %q", got)
	}
	if len(*yanks) != 1 || (*yanks)[0] != "[[P1]]" {
		t.Fatalf("yank: got %q want [[[P1]]]", *yanks)
	}
}

// atomAtEnd and atomAtStart seed a range that touches a line boundary, which is
// where a unit walk can stop making progress.
func atomProviderOnLineAtEnd(lines []string) []AtomicRange {
	r := []rune(lines[0])
	if len(r) == 0 {
		return nil
	}
	return []AtomicRange{{StartLine: 0, StartCol: 0, EndLine: 0, EndCol: len(r)}}
}

// TestAtomic_MotionsTerminateWhenRangeMeetsLineBoundary covers the motions that
// walk by unit. A range at the end of a line must end the walk, not repeat it.
func TestAtomic_MotionsTerminateWhenRangeMeetsLineBoundary(t *testing.T) {
	cases := []struct{ name, value, keys string }{
		{"w with the range ending the line", "[[AB]] tail", "$w"},
		{"W with the range ending the line", "[[AB]] tail", "$W"},
		{"dw with the range ending the line", "[[AB]] tail", "$dw"},
		{"cw with the range ending the line", "[[AB]] tail", "$cw"},
		{"yw with the range ending the line", "[[AB]] tail", "$yw"},
		{"2w over adjacent ranges", "[[A]][[B]]", "2w"},
		{"e at the last range of the line", "x [[AB]]", "$e"},
		{"b at a range starting the line", "[[AB]] tail", "$b"},
		{"B at a range starting the line", "[[AB]] tail", "$B"},
		{"db at a range starting the line", "[[AB]] tail", "$db"},
		{"cb at a range starting the line", "[[AB]] tail", "$cb"},
		{"yb at a range starting the line", "[[AB]] tail", "$yb"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			done := make(chan Model, 1)
			go func() { done <- atomKeysRun(tc.value, tc.keys) }()
			select {
			case m := <-done:
				_ = m.Value()
			case <-time.After(2 * time.Second):
				t.Fatal("motion did not terminate: a unit walk is looping")
			}
		})
	}
}

// atomKeysRun seeds a vim textarea with "[[...]]" ranges and runs keys.
func atomKeysRun(value, keys string) Model {
	m := New()
	m.Focus()
	m.SetVimEnabled(true)
	m.SetValue(value)
	m.row, m.col = 0, 0
	m.SetAtomicRanges(bracketSpans)
	for _, r := range keys {
		m, _ = m.Update(keyPress(r))
	}
	return m
}

// TestAtomic_CursorNeverInsideAfterEscOrHostSet covers the invariant after the
// paths that do not move the cursor themselves: Esc, and a host that sets the
// cursor into a range.
func TestAtomic_CursorNeverInsideAfterEscOrHostSet(t *testing.T) {
	t.Run("esc after the host places the cursor inside", func(t *testing.T) {
		m := vimSetup(t)
		m.SetValue("pre [[P1]] post")
		m.SetAtomicRanges(bracketSpans)
		m.row, m.col = 0, 6 // inside the range
		m, _ = m.Update(keyEsc())
		assertNotInsideAtom(t, m)
	})
	t.Run("host-set cursor inside, then a no-op key", func(t *testing.T) {
		m := vimSetup(t)
		m.SetValue("pre [[P1]] post")
		m.SetAtomicRanges(bracketSpans)
		m.row, m.col = 0, 6
		m, _ = m.Update(keyPress('z')) // unbound key
		assertNotInsideAtom(t, m)
	})
	t.Run("insert escape leaves the cursor outside", func(t *testing.T) {
		m := vimSetup(t)
		m.SetValue("pre [[P1]] post")
		m.SetAtomicRanges(bracketSpans)
		m.row, m.col = 0, 6
		m, _ = m.Update(keyPress('i'))
		m, _ = m.Update(keyEsc())
		assertNotInsideAtom(t, m)
	})
}

// TestAtomic_XNeverShredsARange covers the consequence of a cursor inside a
// range: a counted delete used to remove runes from the middle of the marker.
func TestAtomic_XNeverShredsARange(t *testing.T) {
	m := vimSetup(t)
	m.SetValue("pre [[P1]] post")
	m.SetAtomicRanges(bracketSpans)
	m.row, m.col = 0, 6
	for _, r := range "3x" {
		m, _ = m.Update(keyPress(r))
	}
	if got := m.Value(); strings.Contains(got, "P1]] post") || strings.Contains(got, "pre [[P1]") {
		t.Fatalf("a counted delete shredded the range: %q", got)
	}
	// The cursor snapped to the range start, so 3x is the range, then a space,
	// then "p". No rune from inside the range may survive or change.
	if got := m.Value(); got != "pre ost" {
		t.Fatalf("value: got %q want %q", got, "pre ost")
	}
}

// assertNotInsideAtom fails when the cursor is strictly inside a range.
func assertNotInsideAtom(t *testing.T, m Model) {
	t.Helper()
	for _, a := range bracketSpans(strings.Split(m.Value(), "\n")) {
		if m.Line() == a.StartLine && m.Column() > a.StartCol && m.Column() < a.EndCol {
			t.Fatalf("cursor rested inside a range at col %d (range %d..%d)", m.Column(), a.StartCol, a.EndCol)
		}
	}
}

// TestAtomic_CaseOperatorsNeverTouchAtomRunes covers the rule that an operator
// which changes text changes the text around an atom, never its runes. The atom
// must come out byte-identical or the host loses the paste it stands for.
func TestAtomic_CaseOperatorsNeverTouchAtomRunes(t *testing.T) {
	const atom = "[[P1]]"
	cases := []struct {
		name, keys string
	}{
		{"gUw", "gUw"},
		{"guw", "guw"},
		{"gUU", "gUU"},
		{"g~~", "g~~"},
		{"~ with a count", "3~"},
		{"r over the atom", "rZ"},
		{"v~ over the atom", "vll~"},
		{"V~ over the atom line", "V~"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := vimSetup(t)
			m.SetValue(atom + " cd")
			m.row, m.col = 0, 0
			m.SetAtomicRanges(bracketSpans)
			for _, r := range tc.keys {
				m, _ = m.Update(keyPress(r))
			}
			if !strings.Contains(m.Value(), atom) {
				t.Fatalf("the atom was rewritten: %q", m.Value())
			}
			if got := bracketSpans(strings.Split(m.Value(), "\n")); len(got) != 1 {
				t.Fatalf("the atom stopped being a range: %q", m.Value())
			}
		})
	}
}

// TestAtomic_CaseOperatorActsOnTextBesideAtom covers the other half of the
// rule: text that is not the atom is still transformed.
func TestAtomic_CaseOperatorActsOnTextBesideAtom(t *testing.T) {
	m := vimSetup(t)
	m.SetValue("cd " + "[[P1]]")
	m.row, m.col = 0, 0
	m.SetAtomicRanges(bracketSpans)
	for _, r := range "gUw" {
		m, _ = m.Update(keyPress(r))
	}
	if got := m.Value(); got != "CD [[P1]]" {
		t.Fatalf("value: got %q want %q", got, "CD [[P1]]")
	}
}

// TestAtomic_CountedOperatorCoversWholeRanges covers a count that spans more
// than one range: each unit is taken whole, so no interior rune survives.
func TestAtomic_CountedOperatorCoversWholeRanges(t *testing.T) {
	cases := []struct {
		name, value, keys, want string
	}{
		{"9dw takes every word to the end of the line", "[[A]] b c", "9dw", ""},
		{"2dw takes the range then the next word", "[[A]] bb c", "2dw", "c"},
		{"9dw over adjacent ranges", "[[A]][[B]] c", "9dw", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := vimSetup(t)
			m.SetValue(tc.value)
			m.row, m.col = 0, 0
			m.SetAtomicRanges(bracketSpans)
			for _, r := range tc.keys {
				m, _ = m.Update(keyPress(r))
			}
			if got := m.Value(); got != tc.want {
				t.Fatalf("value: got %q want %q", got, tc.want)
			}
		})
	}
}

// TestAtomic_ProviderCalledOnlyWhenTextChanges covers the cache: cursor-only
// keys must not re-run the provider, and an edit must.
func TestAtomic_ProviderCalledOnlyWhenTextChanges(t *testing.T) {
	m := vimSetup(t)
	m.SetValue("[[P1]] tail")
	calls := 0
	m.SetAtomicRanges(func(lines []string) []AtomicRange {
		calls++
		return bracketSpans(lines)
	})
	start := calls
	for _, r := range "hlll" {
		m, _ = m.Update(keyPress(r))
	}
	if calls != start {
		t.Fatalf("cursor-only keys re-ran the provider %d times", calls-start)
	}
	before := calls
	m, _ = m.Update(keyPress('x'))
	if calls == before {
		t.Fatal("an edit must re-run the provider")
	}
}

// TestAtomic_DollarCoversRangeEndingTheLine covers `d$` and `y$` where a range
// ends the line: `$` snaps the cursor to the range start, so the operator must
// still reach the end of the line and take the range whole.
func TestAtomic_DollarCoversRangeEndingTheLine(t *testing.T) {
	cases := []struct {
		name, keys, want, yank string
	}{
		{"d$ with the range ending the line", "d$", "pre ", "[[P1]]"},
		{"y$ with the range ending the line", "y$", "pre [[P1]]", "[[P1]]"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m, yanks := newAtomHarness(t, "pre [[P1]]", 0, len("pre "))
			for _, r := range tc.keys {
				m, _ = m.Update(keyPress(r))
			}
			if got := m.Value(); got != tc.want {
				t.Fatalf("value: got %q want %q", got, tc.want)
			}
			if len(*yanks) != 1 || (*yanks)[0] != tc.yank {
				t.Fatalf("yank: got %q want [%q]", *yanks, tc.yank)
			}
		})
	}
}

// TestAtomic_HFromRangeEndTakesWholeRange covers `dh` at a range's exclusive
// end: the marker text contains word-run chars, so a bare rune step back would
// remove one rune of the unit. Stepping left must take the whole range.
func TestAtomic_HFromRangeEndTakesWholeRange(t *testing.T) {
	h, yanks := newAtomHarness(t, "pre [[P1]] post", 0, 10)
	m := h
	m.row, m.col = 0, 10 // exclusive end of the range
	for _, r := range "dh" {
		m, _ = m.Update(keyPress(r))
	}
	if got := m.Value(); got != "pre  post" {
		t.Fatalf("value: got %q want %q", got, "pre  post")
	}
	if len(*yanks) != 1 || (*yanks)[0] != "[[P1]]" {
		t.Fatalf("yank: got %q want [[[P1]]]", *yanks)
	}
}

// TestAtomic_ReinstallSameProviderKeepsCache covers a host that hands back the
// same provider on every key press. Re-installing the same function must not
// throw the cache away, or the provider runs on every key regardless of whether
// the text changed.
func TestAtomic_ReinstallSameProviderKeepsCache(t *testing.T) {
	host := &countingProvider{}
	m := vimSetup(t)
	m.SetValue("[[P1]] tail")
	m.SetAtomicRanges(host.ranges)
	base := host.calls

	for _, r := range "hll" {
		m.SetAtomicRanges(host.ranges)
		m, _ = m.Update(keyPress(r))
	}
	if host.calls != base {
		t.Fatalf("re-installing the same provider re-ran it %d times", host.calls-base)
	}
}

// countingProvider counts how many times its ranges function ran.
func (c *countingProvider) ranges(lines []string) []AtomicRange {
	c.calls++
	return bracketSpans(lines)
}

// countingProvider is a provider that records how often it is consulted.
type countingProvider struct{ calls int }

// TestAtomic_EndOfLineInsertWithProvider covers the keys that leave the cursor
// past the last rune in Insert or Replace mode. A provider being installed must
// not pull that cursor back onto the last rune, which is a Normal-mode rule.
func TestAtomic_EndOfLineInsertWithProvider(t *testing.T) {
	tests := []struct {
		name     string
		value    string
		keys     string
		wantRow  int
		wantCol  int
		wantMode VimMode
		wantVal  string
	}{
		{"A on the first line", "hello\nworld", "A", 0, 5, ModeInsert, "hello\nworld"},
		{"A on a later line", "hello\nworld", "jA", 1, 5, ModeInsert, "hello\nworld"},
		{"A on a single line", "hello", "A", 0, 5, ModeInsert, "hello"},
		{"A on a line ending in a range", "hello\nfoo [[P1]]", "jA", 1, 10, ModeInsert, "hello\nfoo [[P1]]"},
		{"a on the last rune", "ab\ncd", "j$a", 1, 2, ModeInsert, "ab\ncd"},
		{"R past the end of the line", "ab\ncd", "Rxyz", 0, 3, ModeReplace, "xyz\ncd"},
		{"$ stays on the last rune", "hello\nworld", "j$", 1, 4, ModeNormal, "hello\nworld"},
		{"$ past a trailing range rests on its start", "hello\nfoo [[P1]]", "j$", 1, 4, ModeNormal, "hello\nfoo [[P1]]"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := atomKeysRun(tt.value, tt.keys)
			if m.row != tt.wantRow || m.col != tt.wantCol || m.VimMode() != tt.wantMode {
				t.Fatalf("got row=%d col=%d mode=%v, want row=%d col=%d mode=%v",
					m.row, m.col, m.VimMode(), tt.wantRow, tt.wantCol, tt.wantMode)
			}
			if got := m.Value(); got != tt.wantVal {
				t.Fatalf("value = %q, want %q", got, tt.wantVal)
			}
		})
	}
}
