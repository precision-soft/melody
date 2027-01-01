package output

import (
    "slices"

    "github.com/precision-soft/melody/v4/exception"
)

/* TableBuilder is not safe for concurrent use: a command that assembles its table from parallel work funnels the rows through one goroutine — a channel the workers send to — rather than sharing the builder between them. */
type TableBuilder struct {
    table TableData
}

func NewTableBuilder() *TableBuilder {
    return &TableBuilder{
        table: TableData{
            SummaryLines: []string{},
            Blocks:       []TableBlock{},
        },
    }
}

func (instance *TableBuilder) AddSummaryLine(line string) *TableBuilder {
    instance.table.SummaryLines = append(instance.table.SummaryLines, line)
    return instance
}

/* AddBlock keeps a copy of the columns, so a caller reusing its slice does not change a block already added. */
func (instance *TableBuilder) AddBlock(
    title string,
    columns []string,
) *TableBlockBuilder {
    block := TableBlock{
        Title:   title,
        Columns: slices.Clone(columns),
        Rows:    [][]string{},
    }

    instance.table.Blocks = append(instance.table.Blocks, block)

    /* the owner and the index, never a pointer into the slice: a later AddBlock can reallocate Blocks */
    return &TableBlockBuilder{
        owner: instance,
        index: len(instance.table.Blocks) - 1,
    }
}

func (instance *TableBuilder) Build() *TableData {
    return &instance.table
}

type TableBlockBuilder struct {
    owner *TableBuilder
    index int
}

/* AddRow appends a row of exactly the block's column count, or the separator marker; the builder keeps a copy, so a caller reusing its slice does not change a built row. */
func (instance *TableBlockBuilder) AddRow(cells []string) *TableBlockBuilder {
    block := &instance.owner.table.Blocks[instance.index]

    /* a row whose cell count disagrees with the declared columns is refused, since the printer sizes by the columns alone and would drop or blank a cell silently; the separator row is a single-token marker the printer expands */
    if len(cells) != len(block.Columns) && false == isSeparatorCells(cells) {
        exception.Panic(
            exception.NewError(
                "table row cell count does not match the block columns",
                map[string]any{
                    "blockTitle":  block.Title,
                    "columnCount": len(block.Columns),
                    "cellCount":   len(cells),
                },
                nil,
            ),
        )
    }

    block.Rows = append(block.Rows, slices.Clone(cells))

    return instance
}

func isSeparatorCells(cells []string) bool {
    if 1 != len(cells) {
        return false
    }

    return TableRowSeparatorToken == cells[0]
}
