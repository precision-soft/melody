package cli

import (
    "fmt"
    "io"
    "strconv"
    "strings"
    "unicode"
    "unicode/utf8"
)

/* fprintTable renders into the command's own writer and answers the first write that failed, so a table the operator never received does not exit zero. Every cell is written with its control characters escaped, since a name is editor-supplied text and a newline or a terminal escape in it would forge a row or repaint the operator's terminal. The widths are counted in runes of the escaped text, not bytes: a multi-byte name padded by its byte length shifts every separator to its right and misaligns the table. */
func fprintTable(writer io.Writer, headers []string, rows [][]string) error {
    headers = escapeControlCells(headers)
    escapedRows := make([][]string, 0, len(rows))
    for _, row := range rows {
        escapedRows = append(escapedRows, escapeControlCells(row))
    }
    rows = escapedRows

    widths := make([]int, len(headers))
    for index, header := range headers {
        widths[index] = utf8.RuneCountInString(header)
    }

    for _, row := range rows {
        for index, cell := range row {
            if utf8.RuneCountInString(cell) > widths[index] {
                widths[index] = utf8.RuneCountInString(cell)
            }
        }
    }

    if rowErr := printRow(writer, headers, widths); nil != rowErr {
        return rowErr
    }
    if separatorErr := printSeparator(writer, widths); nil != separatorErr {
        return separatorErr
    }

    for _, row := range rows {
        if rowErr := printRow(writer, row, widths); nil != rowErr {
            return rowErr
        }
    }

    return nil
}

func escapeControlCells(cells []string) []string {
    escaped := make([]string, 0, len(cells))
    for _, cell := range cells {
        escaped = append(escaped, escapeControl(cell))
    }

    return escaped
}

func escapeControl(text string) string {
    var builder strings.Builder
    for _, character := range text {
        if true == unicode.IsControl(character) {
            quoted := strconv.QuoteRune(character)
            builder.WriteString(quoted[1 : len(quoted)-1])

            continue
        }

        builder.WriteRune(character)
    }

    return builder.String()
}

func printRow(writer io.Writer, columns []string, widths []int) error {
    parts := make([]string, 0, len(columns))
    for index, column := range columns {
        padding := widths[index] - utf8.RuneCountInString(column)
        parts = append(parts, column+strings.Repeat(" ", padding))
    }

    _, writeErr := fmt.Fprintln(writer, strings.Join(parts, "  |  "))

    return writeErr
}

func printSeparator(writer io.Writer, widths []int) error {
    parts := make([]string, 0, len(widths))
    for _, width := range widths {
        parts = append(parts, strings.Repeat("-", width))
    }

    _, writeErr := fmt.Fprintln(writer, strings.Join(parts, "--+--"))

    return writeErr
}
