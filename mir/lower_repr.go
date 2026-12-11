package mir

import (
	"strconv"

	"github.com/TechDufus/go-rust/syntax"
)

// reprPack is the N of a struct's `#[repr(packed(N))]` (1 for `packed`), or 0.
func reprPack(it syntax.Item) int {
	si, ok := it.(*syntax.StructItem)
	if !ok {
		return 0
	}
	for _, a := range si.Attrs {
		if a.Path != "repr" {
			continue
		}
		for i, tok := range a.Tokens {
			if tok.Text != "packed" {
				continue
			}
			if i+2 < len(a.Tokens) && a.Tokens[i+1].Text == "(" {
				if n, err := strconv.Atoi(a.Tokens[i+2].Text); err == nil && n > 0 {
					return n
				}
			}
			return 1
		}
	}
	return 0
}

// reprAlign is the N of a struct's `#[repr(align(N))]`, or 0.
func reprAlign(it syntax.Item) int {
	si, ok := it.(*syntax.StructItem)
	if !ok {
		return 0
	}
	for _, a := range si.Attrs {
		if a.Path != "repr" {
			continue
		}
		for i, tok := range a.Tokens {
			if tok.Text == "align" && i+2 < len(a.Tokens) && a.Tokens[i+1].Text == "(" {
				if n, err := strconv.Atoi(a.Tokens[i+2].Text); err == nil && n > 0 {
					return n
				}
			}
		}
	}
	return 0
}
