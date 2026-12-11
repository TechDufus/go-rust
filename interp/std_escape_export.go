package interp

import "sync"

var (
	graphemeExtendOnce   sync.Once
	graphemeExtendRanges [][2]rune
)

// GraphemeExtendRanges are the inclusive code point ranges with the
// Grapheme_Extend property that str::escape_debug leaves unescaped after the
// first character (shared with the native backend).
func GraphemeExtendRanges() [][2]rune {
	graphemeExtendOnce.Do(func() {
		start := rune(-1)
		for r := rune(0x300); r <= 0x10FFFF; r++ {
			if chGraphemeExtend(r) {
				if start < 0 {
					start = r
				}
			} else if start >= 0 {
				graphemeExtendRanges = append(graphemeExtendRanges, [2]rune{start, r - 1})
				start = -1
			}
		}
		if start >= 0 {
			graphemeExtendRanges = append(graphemeExtendRanges, [2]rune{start, 0x10FFFF})
		}
	})
	return graphemeExtendRanges
}
