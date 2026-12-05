package output

import (
    "fmt"
    "io"
    "sort"
    "strings"
    "time"

    "github.com/precision-soft/melody/v4/bound"
    "github.com/precision-soft/melody/v4/exception"
    "github.com/precision-soft/melody/v4/internal"
)

/* escapeLine keeps a single-line channel single-line and inert on a terminal: summaries, titles, warnings and error texts may carry client-written values, and an embedded carriage return or escape sequence would forge what the report says. The escaping is visible, \x1b where the terminal would have obeyed it. */
func escapeLine(value string) string {
    return internal.EscapeControlCharacters(value)
}

const TableRowSeparatorToken = "__melody_table_separator__"

const defaultTableMinColumnWidth = 4

const defaultTableMaxWidth = 120

/* TablePrinterConfig is what a table printer is built with; every zero value is the default. */
type TablePrinterConfig struct {
    /* MaxWidth caps a table's width in characters: absent is 120, a value is at least 1, unlimited lets the table be as wide as its content. */
    MaxWidth bound.Count
}

var tablePrinterMaxWidthRule = bound.Rule[int]{
    Name:              "TablePrinterConfig.MaxWidth",
    Default:           defaultTableMaxWidth,
    Minimum:           1,
    UnlimitedAdmitted: true,
}

/* NewTablePrinter answers a table printer; a MaxWidth its rule does not admit panics naming the field. */
func NewTablePrinter(config TablePrinterConfig) *TablePrinter {
    maxWidth, resolveErr := bound.Resolve(config.MaxWidth, tablePrinterMaxWidthRule)
    if nil != resolveErr {
        exception.Panic(exception.FromError(resolveErr))
    }

    if true == maxWidth.Unlimited {
        return &TablePrinter{tableMaxWidth: 0}
    }

    return &TablePrinter{
        tableMaxWidth: maxWidth.Value,
    }
}

type TablePrinter struct {
    tableMaxWidth int
}

/* errorTrackingWriter remembers the first write failure and swallows the rest, so Print can refuse a truncated report without threading every result through the layout helpers. The sink is the application's, so a short write without an error is remembered as io.ErrShortWrite, as io.Copy reads it; a negative count reads as short. */
type errorTrackingWriter struct {
    writer   io.Writer
    firstErr error
}

func (instance *errorTrackingWriter) Write(payload []byte) (int, error) {
    if nil != instance.firstErr {
        return len(payload), nil
    }

    written, writeErr := instance.writer.Write(payload)
    if nil != writeErr {
        instance.firstErr = writeErr
    } else if written < len(payload) {
        instance.firstErr = io.ErrShortWrite
    }

    return len(payload), nil
}

func (instance *TablePrinter) Print(
    writer io.Writer,
    envelope Envelope,
    options Options,
) error {
    tracking := &errorTrackingWriter{writer: writer}
    writer = tracking

    if false == options.Quiet {
        _, _ = fmt.Fprintf(writer, "COMMAND: %s\n", escapeLine(envelope.Meta.Command))
        _, _ = fmt.Fprintf(
            writer,
            "STARTED AT: %s\n",
            envelope.Meta.StartedAt.Format(time.DateTime),
        )

        if "" != envelope.Meta.Version.Application {
            _, _ = fmt.Fprintf(writer, "APPLICATION: %s\n", escapeLine(envelope.Meta.Version.Application))
        }
        if "" != envelope.Meta.Version.Melody {
            _, _ = fmt.Fprintf(writer, "MELODY: %s\n", escapeLine(envelope.Meta.Version.Melody))
        }
        if "" != envelope.Meta.Version.Go {
            _, _ = fmt.Fprintf(writer, "GO: %s\n", escapeLine(envelope.Meta.Version.Go))
        }

        _, _ = fmt.Fprintln(writer)
    }

    if nil != envelope.Table {
        for _, line := range envelope.Table.SummaryLines {
            _, _ = fmt.Fprintln(writer, escapeLine(line))
        }
        if 0 != len(envelope.Table.SummaryLines) {
            _, _ = fmt.Fprintln(writer)
        }

        for _, block := range envelope.Table.Blocks {
            if "" != block.Title {
                _, _ = fmt.Fprintln(writer, escapeLine(block.Title))
            }

            instance.printTableBlock(writer, block)

            _, _ = fmt.Fprintln(writer)
        }
    }

    /* the warnings are printed under quiet too: quiet suppresses decoration, and a warning is what the command said beside its result; only the warning details stay behind verbose */
    if 0 != len(envelope.Warnings) {
        _, _ = fmt.Fprintln(writer, "WARNINGS:")
        for _, warning := range envelope.Warnings {
            _, _ = fmt.Fprintf(writer, "- %s\n", escapeLine(warning.Message))

            if true == options.Verbose && nil != warning.Details && 0 != len(warning.Details) {
                keys := make([]string, 0, len(warning.Details))
                for key := range warning.Details {
                    keys = append(keys, key)
                }
                sort.Strings(keys)

                for _, key := range keys {
                    _, _ = fmt.Fprintf(writer, "  %s: %s\n", escapeLine(key), escapeLine(fmt.Sprintf("%v", warning.Details[key])))
                }
            }
        }
    }

    /* the error is rendered whole regardless of quiet: this printer is the only presentation the default format has */
    if nil != envelope.Error {
        _, _ = fmt.Fprintf(writer, "ERROR: %s\n", escapeLine(envelope.Error.Message))

        if "" != envelope.Error.Code {
            _, _ = fmt.Fprintf(writer, "  code: %s\n", escapeLine(envelope.Error.Code))
        }

        instance.printSortedDetails(writer, envelope.Error.Details, "  ")

        if nil != envelope.Error.Cause {
            _, _ = fmt.Fprintf(writer, "  cause: %s\n", escapeLine(envelope.Error.Cause.Message))
            instance.printSortedDetails(writer, envelope.Error.Cause.Details, "    ")
        }
    }

    return tracking.firstErr
}

func (instance *TablePrinter) printSortedDetails(writer io.Writer, details map[string]any, indent string) {
    if 0 == len(details) {
        return
    }

    keys := make([]string, 0, len(details))
    for key := range details {
        if "" == key {
            continue
        }

        keys = append(keys, key)
    }
    sort.Strings(keys)

    for _, key := range keys {
        _, _ = fmt.Fprintf(writer, "%s%s: %s\n", indent, escapeLine(key), escapeLine(fmt.Sprintf("%v", details[key])))
    }
}

func (instance *TablePrinter) printTableBlock(writer io.Writer, block TableBlock) {
    block = sanitizeTableBlock(block)

    columnWidths := instance.calculateColumnWidthsWithMaxWidth(block, instance.tableMaxWidth)

    instance.printRowWrapped(writer, block.Columns, columnWidths)
    instance.printSeparator(writer, columnWidths)

    previousWasSeparator := true

    for _, row := range block.Rows {
        if true == instance.isSeparatorRow(row) {
            if true == previousWasSeparator {
                continue
            }

            instance.printSeparator(writer, columnWidths)
            previousWasSeparator = true

            continue
        }

        instance.printRowWrapped(writer, row, columnWidths)
        previousWasSeparator = false
    }
}

/* sanitizeTableBlock escapes the control characters of every column and cell before the widths are computed, so the escaped spelling is the one counted and wrapped. A newline stays a real line break, and a separator row keeps its token. */
func sanitizeTableBlock(block TableBlock) TableBlock {
    sanitizedColumns := make([]string, len(block.Columns))
    for index, column := range block.Columns {
        sanitizedColumns[index] = internal.EscapeControlCharactersKeepingNewlines(column)
    }

    sanitizedRows := make([][]string, len(block.Rows))
    for rowIndex, row := range block.Rows {
        if 1 == len(row) && TableRowSeparatorToken == row[0] {
            sanitizedRows[rowIndex] = row

            continue
        }

        sanitizedRow := make([]string, len(row))
        for cellIndex, cell := range row {
            sanitizedRow[cellIndex] = internal.EscapeControlCharactersKeepingNewlines(cell)
        }
        sanitizedRows[rowIndex] = sanitizedRow
    }

    return TableBlock{
        Title:   block.Title,
        Columns: sanitizedColumns,
        Rows:    sanitizedRows,
    }
}

/* cellDisplayWidth measures a cell by its widest line, since this printer keeps a newline as a real line break. */
func cellDisplayWidth(value string) int {
    widestLineWidth := 0

    for _, line := range strings.Split(value, "\n") {
        lineWidth := internal.DisplayWidth(line)
        if widestLineWidth < lineWidth {
            widestLineWidth = lineWidth
        }
    }

    return widestLineWidth
}

func (instance *TablePrinter) calculateColumnWidthsWithMaxWidth(block TableBlock, maxWidth int) []int {
    columnCount := len(block.Columns)
    widths := make([]int, columnCount)

    /* the measure is display cells, not runes: a CJK ideogram or an emoji occupies two cells and a combining mark none */
    for index, column := range block.Columns {
        widths[index] = cellDisplayWidth(column)
    }

    for _, row := range block.Rows {
        if true == instance.isSeparatorRow(row) {
            continue
        }

        for index := 0; index < columnCount; index++ {
            if index >= len(row) {
                continue
            }
            cellWidth := cellDisplayWidth(row[index])
            if widths[index] < cellWidth {
                widths[index] = cellWidth
            }
        }
    }

    instance.shrinkWidthsToFitMaxWidth(block, widths, maxWidth)

    return widths
}

func (instance *TablePrinter) shrinkWidthsToFitMaxWidth(block TableBlock, widths []int, maxWidth int) {
    if 0 == len(widths) {
        return
    }
    if 1 > maxWidth {
        return
    }

    columnCount := len(widths)
    minWidths := make([]int, columnCount)

    for index := 0; index < columnCount; index++ {
        minWidth := defaultTableMinColumnWidth
        columnWidth := cellDisplayWidth(block.Columns[index])
        if minWidth < columnWidth {
            minWidth = columnWidth
        }
        minWidths[index] = minWidth

        if widths[index] < minWidth {
            widths[index] = minWidth
        }
    }

    availableContentWidth := maxWidth - 4 - (3 * (columnCount - 1))
    if 1 > availableContentWidth {
        availableContentWidth = 1
    }

    currentContentWidth := 0
    for _, width := range widths {
        currentContentWidth = currentContentWidth + width
    }

    for currentContentWidth > availableContentWidth {
        widestIndex := -1
        widestWidth := 0

        for index := 0; index < columnCount; index++ {
            if widths[index] <= minWidths[index] {
                continue
            }

            if widths[index] > widestWidth {
                widestWidth = widths[index]
                widestIndex = index
            }
        }

        if -1 == widestIndex {
            break
        }

        widths[widestIndex] = widths[widestIndex] - 1
        currentContentWidth = currentContentWidth - 1
    }
}

func (instance *TablePrinter) isSeparatorRow(row []string) bool {
    if 1 != len(row) {
        return false
    }

    return TableRowSeparatorToken == row[0]
}

func (instance *TablePrinter) printSeparator(writer io.Writer, widths []int) {
    cells := make([]string, len(widths))
    for index, width := range widths {
        cells[index] = strings.Repeat("-", width)
    }

    _, _ = fmt.Fprintf(writer, "| %s |\n", strings.Join(cells, " | "))
}

func (instance *TablePrinter) printRowWrapped(writer io.Writer, cells []string, widths []int) {
    wrappedCells := make([][]string, len(widths))
    maxLines := 1

    for index, width := range widths {
        value := ""
        if index < len(cells) {
            value = cells[index]
        }

        lines := instance.wrapCellValue(value, width)
        wrappedCells[index] = lines
        if maxLines < len(lines) {
            maxLines = len(lines)
        }
    }

    for lineIndex := 0; lineIndex < maxLines; lineIndex++ {
        lineCells := make([]string, len(widths))
        for cellIndex, width := range widths {
            value := ""
            if lineIndex < len(wrappedCells[cellIndex]) {
                value = wrappedCells[cellIndex][lineIndex]
            }

            valueWidth := internal.DisplayWidth(value)
            if valueWidth < width {
                value = value + strings.Repeat(" ", width-valueWidth)
            }
            lineCells[cellIndex] = value
        }

        _, _ = fmt.Fprintf(writer, "| %s |\n", strings.Join(lineCells, " | "))
    }
}

func (instance *TablePrinter) wrapCellValue(value string, width int) []string {
    if "" == value {
        return []string{""}
    }
    normalized := strings.ReplaceAll(value, "\r\n", "\n")
    normalized = strings.ReplaceAll(normalized, "\r", "\n")

    split := strings.Split(normalized, "\n")
    if 1 >= width {
        return split
    }
    if 0 == len(split) {
        return []string{""}
    }

    lines := make([]string, 0, len(split))
    for _, splitLine := range split {
        if "" == splitLine {
            lines = append(lines, "")
            continue
        }

        /* the wrap slices by the same display-cell measure as the widths; the first unit of a line is always taken, so a unit wider than the column cannot wrap forever */
        splitRunes := []rune(splitLine)
        for 0 < len(splitRunes) {
            lineWidth := 0
            takeCount := 0

            for takeCount < len(splitRunes) {
                unitLength := escapeUnitLength(splitRunes[takeCount:], width)
                unitWidth := 0
                for _, unitRune := range splitRunes[takeCount : takeCount+unitLength] {
                    unitWidth = unitWidth + internal.RuneDisplayWidth(unitRune)
                }
                if 0 < takeCount && width < lineWidth+unitWidth {
                    break
                }

                lineWidth = lineWidth + unitWidth
                takeCount = takeCount + unitLength
            }

            lines = append(lines, string(splitRunes[:takeCount]))
            splitRunes = splitRunes[takeCount:]
        }
    }

    if 0 == len(lines) {
        return []string{""}
    }

    return lines
}

/* escapeUnitLength answers how many runes the wrap keeps together from the start of runes: a backslash with the rune after it, the hexadecimal digits of a \x, \u or \U spelling included while the whole spelling fits the width, so a wrapped line never ends inside an escape a reader would split on */
func escapeUnitLength(runes []rune, width int) int {
    if '\\' != runes[0] || 2 > len(runes) {
        return 1
    }

    digitCount := 0
    switch runes[1] {
    case 'x':
        digitCount = 2
    case 'u':
        digitCount = 4
    case 'U':
        digitCount = 8
    }

    if 0 == digitCount || width < 2+digitCount || len(runes) < 2+digitCount {
        return 2
    }

    for _, digit := range runes[2 : 2+digitCount] {
        if false == isHexadecimalDigit(digit) {
            return 2
        }
    }

    return 2 + digitCount
}

func isHexadecimalDigit(value rune) bool {
    return ('0' <= value && '9' >= value) || ('a' <= value && 'f' >= value) || ('A' <= value && 'F' >= value)
}

var _ Printer = (*TablePrinter)(nil)
