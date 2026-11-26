package textarea

import "testing"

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
