package diff

import (
	"strings"
	"testing"
)

// TestUnifiedIdentical checks that equal texts produce no diff.
func TestUnifiedIdentical(t *testing.T) {
	text := "раз\nдва\nтри\n"
	if got := Unified(text, text, 3); got != "" {
		t.Errorf("Unified(identical) = %q, want empty", got)
	}
}

// TestUnifiedInsert checks a single insertion hunk.
func TestUnifiedInsert(t *testing.T) {
	oldText := "раз\nдва\nтри\n"
	newText := "раз\nновая\nдва\nтри\n"
	got := Unified(oldText, newText, 3)
	if !strings.Contains(got, "+новая") {
		t.Errorf("the insertion is missing: %q", got)
	}
	if !strings.Contains(got, "@@ -1,3 +1,4 @@") {
		t.Errorf("the hunk header is wrong: %q", got)
	}
	if !strings.Contains(got, " два") || !strings.Contains(got, " три") {
		t.Errorf("the context lines are missing: %q", got)
	}
}

// TestUnifiedDeleteReplace checks deletion and replacement hunks.
func TestUnifiedDeleteReplace(t *testing.T) {
	oldText := "а\nб\nв\nг\nд\n"
	newText := "а\nв\nг\nЕ\nд\n"
	got := Unified(oldText, newText, 1)
	if !strings.Contains(got, "-б") {
		t.Errorf("the deletion is missing: %q", got)
	}
	if !strings.Contains(got, "+Е") {
		t.Errorf("the insertion is missing: %q", got)
	}
	// One line of context keeps the hunks apart: "а" before the deletion
	// and "д" after the insertion.
	if !strings.Contains(got, " а") || !strings.Contains(got, " д") {
		t.Errorf("the context is wrong: %q", got)
	}
}

// TestUnifiedNewFile checks the creation of a file: the old side is empty.
func TestUnifiedNewFile(t *testing.T) {
	got := Unified("", "первая\nвторая\n", 3)
	if !strings.Contains(got, "+первая") || !strings.Contains(got, "+вторая") {
		t.Errorf("the new lines are missing: %q", got)
	}
	if !strings.Contains(got, "@@ -0,0 +1,2 @@") {
		t.Errorf("the header of a new file is wrong: %q", got)
	}
}

// TestUnifiedTwoHunks checks that distant changes become separate hunks.
func TestUnifiedTwoHunks(t *testing.T) {
	var oldLines, newLines []string
	for i := 1; i <= 20; i++ {
		oldLines = append(oldLines, "строка")
	}
	oldLines[1] = "старое-начало"
	oldLines[18] = "старое-конец"
	newLines = append([]string(nil), oldLines...)
	newLines[1] = "новое-начало"
	newLines[18] = "новое-конец"
	got := Unified(strings.Join(oldLines, "\n"), strings.Join(newLines, "\n"), 3)
	n := 0
	for _, line := range strings.Split(got, "\n") {
		if strings.HasPrefix(line, "@@") {
			n++
		}
		if strings.HasPrefix(line, "-строка") {
			t.Errorf("unchanged lines were marked: %q", got)
		}
	}
	if n != 2 {
		t.Errorf("hunk count = %d, want 2: %q", n, got)
	}
}

// TestUnifiedTrailingNewline checks that a missing final newline does not
// confuse the comparison.
func TestUnifiedTrailingNewline(t *testing.T) {
	got := Unified("а\nб", "а\nб\nв", 3)
	if !strings.Contains(got, "+в") {
		t.Errorf("the insertion after a file without a final newline is missing: %q", got)
	}
}
