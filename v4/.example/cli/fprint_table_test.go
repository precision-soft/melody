package cli

import (
    "bytes"
    "strings"
    "testing"
)

func TestFprintTable_EscapesControlCharactersInTheRows(t *testing.T) {
    var output bytes.Buffer
    if printErr := fprintTable(&output, []string{"Name", "Price"}, [][]string{{"a\nb\x1b[31m", "1.00"}}); nil != printErr {
        t.Fatalf("print: %v", printErr)
    }

    lines := strings.Split(strings.TrimSuffix(output.String(), "\n"), "\n")
    if 3 != len(lines) {
        t.Fatalf("expected the header, the separator and one row, got %d lines: %q", len(lines), output.String())
    }

    escaped := `a\nb\x1b[31m`
    if false == strings.HasPrefix(lines[2], escaped+"  |  ") {
        t.Fatalf("expected the escaped name padded to its own width, got %q", lines[2])
    }

    if len(escaped) != len(strings.Split(lines[1], "--+--")[0]) {
        t.Fatalf("expected the column as wide as the escaped name, got %q", lines[1])
    }
}

func TestFprintTable_EscapesTheLineSeparatorsAndKeepsAZeroWidthJoiner(t *testing.T) {
    var output bytes.Buffer
    if printErr := fprintTable(&output, []string{"Name"}, [][]string{{"a\u2028b\u2029c\u200dd"}}); nil != printErr {
        t.Fatalf("print: %v", printErr)
    }

    lines := strings.Split(strings.TrimSuffix(output.String(), "\n"), "\n")
    if 3 != len(lines) || `a\u2028b\u2029c`+"\u200d"+`d` != strings.TrimRight(lines[2], " ") {
        t.Fatalf("expected the separators escaped and the joiner kept, got %q", output.String())
    }
}
