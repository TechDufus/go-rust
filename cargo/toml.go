// Package cargo implements a pure-Go Cargo.toml / Cargo.lock / workspace /
// registry / build.rs driver for gorust.
package cargo

import (
	"fmt"
	"strconv"
	"strings"
)

// ParseTOML parses a TOML document (Cargo.toml or Cargo.lock) into nested
// map[string]any / []any / string / bool / int64 values.
func ParseTOML(src string) (map[string]any, error) {
	p := &tomlParser{src: src}
	return p.parseDoc()
}

type tomlParser struct {
	src string
	pos int
}

func (p *tomlParser) eof() bool { return p.pos >= len(p.src) }

func (p *tomlParser) peek() byte {
	if p.pos >= len(p.src) {
		return 0
	}
	return p.src[p.pos]
}

func (p *tomlParser) skipWSAndComments(newlines bool) {
	for !p.eof() {
		c := p.src[p.pos]
		if c == ' ' || c == '\t' || c == '\r' || (newlines && c == '\n') {
			p.pos++
			continue
		}
		if c == '#' {
			for !p.eof() && p.src[p.pos] != '\n' {
				p.pos++
			}
			continue
		}
		break
	}
}

func (p *tomlParser) parseDoc() (map[string]any, error) {
	root := map[string]any{}
	cur := root
	for {
		p.skipWSAndComments(true)
		if p.eof() {
			break
		}
		if p.peek() == '[' {
			p.pos++
			isArr := false
			if p.peek() == '[' {
				isArr = true
				p.pos++
			}
			keys, err := p.parseKeyPath()
			if err != nil {
				return nil, err
			}
			p.skipWSAndComments(false)
			if p.peek() != ']' {
				return nil, fmt.Errorf("toml: expected ']' at offset %d", p.pos)
			}
			p.pos++
			if isArr {
				if p.peek() != ']' {
					return nil, fmt.Errorf("toml: expected ']]' at offset %d", p.pos)
				}
				p.pos++
			}
			cur = ensureTable(root, keys, isArr)
			continue
		}
		keys, err := p.parseKeyPath()
		if err != nil {
			return nil, err
		}
		p.skipWSAndComments(false)
		if p.peek() != '=' {
			return nil, fmt.Errorf("toml: expected '=' after %v at offset %d", keys, p.pos)
		}
		p.pos++
		p.skipWSAndComments(false)
		val, err := p.parseValue()
		if err != nil {
			return nil, err
		}
		setNested(cur, keys, val)
	}
	return root, nil
}

func ensureTable(root map[string]any, keys []string, isArr bool) map[string]any {
	cur := root
	for i, k := range keys {
		last := i == len(keys)-1
		if last && isArr {
			var arr []any
			if existing, ok := cur[k].([]any); ok {
				arr = existing
			}
			elem := map[string]any{}
			arr = append(arr, elem)
			cur[k] = arr
			return elem
		}
		if existing, ok := cur[k]; ok {
			switch ex := existing.(type) {
			case map[string]any:
				cur = ex
				continue
			case []any:
				if len(ex) > 0 {
					if m, ok2 := ex[len(ex)-1].(map[string]any); ok2 {
						cur = m
						continue
					}
				}
			}
		}
		next := map[string]any{}
		cur[k] = next
		cur = next
	}
	return cur
}

func setNested(cur map[string]any, keys []string, val any) {
	for i := 0; i < len(keys)-1; i++ {
		k := keys[i]
		next, ok := cur[k].(map[string]any)
		if !ok {
			next = map[string]any{}
			cur[k] = next
		}
		cur = next
	}
	cur[keys[len(keys)-1]] = val
}

func (p *tomlParser) parseKeyPath() ([]string, error) {
	var keys []string
	for {
		p.skipWSAndComments(false)
		k, err := p.parseKey()
		if err != nil {
			return nil, err
		}
		keys = append(keys, k)
		p.skipWSAndComments(false)
		if p.peek() == '.' {
			p.pos++
			continue
		}
		break
	}
	return keys, nil
}

func (p *tomlParser) parseKey() (string, error) {
	if p.eof() {
		return "", fmt.Errorf("toml: unexpected EOF parsing key")
	}
	if p.peek() == '"' || p.peek() == '\'' {
		return p.parseString()
	}
	start := p.pos
	for !p.eof() {
		c := p.src[p.pos]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '-' {
			p.pos++
		} else {
			break
		}
	}
	if p.pos == start {
		return "", fmt.Errorf("toml: unexpected char %q at offset %d", p.peek(), p.pos)
	}
	return p.src[start:p.pos], nil
}

func (p *tomlParser) parseValue() (any, error) {
	p.skipWSAndComments(false)
	if p.eof() {
		return nil, fmt.Errorf("toml: unexpected EOF parsing value")
	}
	switch p.peek() {
	case '"', '\'':
		return p.parseString()
	case '[':
		return p.parseArray()
	case '{':
		return p.parseInlineTable()
	}
	start := p.pos
	for !p.eof() {
		c := p.src[p.pos]
		if c == '\n' || c == '\r' || c == '#' || c == ',' || c == ']' || c == '}' || c == ' ' || c == '\t' {
			break
		}
		p.pos++
	}
	tok := p.src[start:p.pos]
	if tok == "true" {
		return true, nil
	}
	if tok == "false" {
		return false, nil
	}
	clean := strings.ReplaceAll(tok, "_", "")
	if n, err := strconv.ParseInt(clean, 0, 64); err == nil {
		return n, nil
	}
	return tok, nil
}

func (p *tomlParser) parseString() (string, error) {
	q := p.peek()
	// Check triple-quoted string
	if p.pos+2 < len(p.src) && p.src[p.pos+1] == q && p.src[p.pos+2] == q {
		p.pos += 3
		if !p.eof() && p.peek() == '\r' {
			p.pos++
		}
		if !p.eof() && p.peek() == '\n' {
			p.pos++
		}
		var b strings.Builder
		for !p.eof() {
			if p.pos+2 < len(p.src) && p.src[p.pos] == q && p.src[p.pos+1] == q && p.src[p.pos+2] == q {
				p.pos += 3
				return b.String(), nil
			}
			if q == '"' && p.src[p.pos] == '\\' && p.pos+1 < len(p.src) {
				p.pos++
				b.WriteByte(p.unescapeByte())
				continue
			}
			b.WriteByte(p.src[p.pos])
			p.pos++
		}
		return "", fmt.Errorf("toml: unterminated multiline string")
	}
	p.pos++
	var b strings.Builder
	for !p.eof() {
		c := p.src[p.pos]
		p.pos++
		if c == q {
			return b.String(), nil
		}
		if q == '"' && c == '\\' && !p.eof() {
			b.WriteByte(p.unescapeByte())
			continue
		}
		b.WriteByte(c)
	}
	return "", fmt.Errorf("toml: unterminated string")
}

func (p *tomlParser) unescapeByte() byte {
	c := p.src[p.pos]
	p.pos++
	switch c {
	case 'n':
		return '\n'
	case 'r':
		return '\r'
	case 't':
		return '\t'
	case '\\':
		return '\\'
	case '"':
		return '"'
	default:
		return c
	}
}

func (p *tomlParser) parseArray() ([]any, error) {
	p.pos++ // '['
	var out []any
	for {
		p.skipWSAndComments(true)
		if p.eof() {
			return nil, fmt.Errorf("toml: unterminated array")
		}
		if p.peek() == ']' {
			p.pos++
			return out, nil
		}
		v, err := p.parseValue()
		if err != nil {
			return nil, err
		}
		out = append(out, v)
		p.skipWSAndComments(true)
		if p.peek() == ',' {
			p.pos++
			continue
		}
		if p.peek() == ']' {
			p.pos++
			return out, nil
		}
		return nil, fmt.Errorf("toml: expected ',' or ']' in array at offset %d", p.pos)
	}
}

func (p *tomlParser) parseInlineTable() (map[string]any, error) {
	p.pos++ // '{'
	out := map[string]any{}
	for {
		p.skipWSAndComments(true)
		if p.eof() {
			return nil, fmt.Errorf("toml: unterminated inline table")
		}
		if p.peek() == '}' {
			p.pos++
			return out, nil
		}
		keys, err := p.parseKeyPath()
		if err != nil {
			return nil, err
		}
		p.skipWSAndComments(false)
		if p.peek() != '=' {
			return nil, fmt.Errorf("toml: expected '=' in inline table at offset %d", p.pos)
		}
		p.pos++
		val, err := p.parseValue()
		if err != nil {
			return nil, err
		}
		setNested(out, keys, val)
		p.skipWSAndComments(true)
		if p.peek() == ',' {
			p.pos++
			continue
		}
		if p.peek() == '}' {
			p.pos++
			return out, nil
		}
		return nil, fmt.Errorf("toml: expected ',' or '}' in inline table at offset %d", p.pos)
	}
}
