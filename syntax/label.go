package syntax

import (
	"strconv"
	"strings"
)

// labelText returns a loop label's name. Labels introduced by a macro
// expansion carry their hygiene mark so they cannot capture (or be
// captured by) labels of the same name at the call site.
func labelText(t Token) string {
	if t.Mark == 0 {
		return t.Text
	}
	return t.Text + "#" + strconv.FormatUint(uint64(t.Mark), 10)
}

// checkLabel reports a label named by a keyword of the edition (`'break:`,
// `'static`, `'_`), which rustc rejects at the definition and at each
// `break`/`continue` naming it. Raw labels (`'r#break`) are fine.
func (p *Parser) checkLabel(t Token) {
	if t.Raw {
		return
	}
	name := strings.TrimPrefix(t.Text, "'")
	kw := name == "_" || strictKeywords[name]
	switch name {
	case "async", "await", "dyn", "try":
		kw = p.edition != Edition2015
	case "gen":
		kw = p.edition >= Edition2024
	}
	if kw {
		p.softErr(t.Pos, "labels cannot use keyword names")
	}
}

// checkLifetime reports a lifetime named by a keyword of the edition
// (`'let`, `'ref`, `'self`), excluding `'static` and `'_`. Raw lifetimes
// (`'r#ref`) are fine.
func (p *Parser) checkLifetime(t Token) {
	if t.Raw || t.Kind != Lifetime {
		return
	}
	name := strings.TrimPrefix(t.Text, "'")
	if name == "static" || name == "_" {
		return
	}
	kw := strictKeywords[name]
	switch name {
	case "async", "await", "dyn", "try":
		kw = p.edition != Edition2015
	case "gen":
		kw = p.edition >= Edition2024
	}
	if kw {
		p.softErr(t.Pos, "lifetimes cannot use keyword names")
	}
}
