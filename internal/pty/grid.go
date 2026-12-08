package pty

import (
	"fmt"
	"otto/internal/core"
)

const DefaultCols uint16 = 80
const DefaultRows uint16 = 24

func ResolveGrid(cols, rows *uint16) (uint16, uint16) {
	c, r := DefaultCols, DefaultRows
	if cols != nil && *cols >= 20 && *cols <= 500 {
		c = *cols
	}
	if rows != nil && *rows >= 5 && *rows <= 200 {
		r = *rows
	}
	return c, r
}
func ValidateResize(cols, rows uint16) error {
	if cols < 2 || cols > 500 || rows < 2 || rows > 300 {
		return core.Error{Kind: core.Invalid, Detail: fmt.Sprintf("terminal dimensions out of range: %dx%d (min 2x2, max 500x300)", cols, rows)}
	}
	return nil
}
func ClampLiveGrid(cols, rows uint16) (uint16, uint16) {
	return min(max(cols, 2), 500), min(max(rows, 2), 300)
}
