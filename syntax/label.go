package syntax

import "strconv"

// labelText returns a loop label's name. Labels introduced by a macro
// expansion carry their hygiene mark so they cannot capture (or be
// captured by) labels of the same name at the call site.
func labelText(t Token) string {
	if t.Mark == 0 {
		return t.Text
	}
	return t.Text + "#" + strconv.FormatUint(uint64(t.Mark), 10)
}
