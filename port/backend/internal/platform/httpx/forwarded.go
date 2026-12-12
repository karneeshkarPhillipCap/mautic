package httpx

import "strings"

// fwdItem is one match of the HeaderUtils::split regex: a token (sep == 0)
// or a separator with the whitespace around it (raw).
type fwdItem struct {
	sep byte
	raw string
}

// splitForwarded copies HeaderUtils::split($h, ',;=') followed by
// HeaderUtils::combine for each element, as Request::getTrustedValues uses
// them (vendor/symfony/http-foundation/HeaderUtils.php lines 45-100 and
// 259-300). Each map has lowercase parameter names. A parameter with no
// "=" gets the value "1": PHP stores true and later casts it to a string.
func splitForwarded(h string) []map[string]string {
	items := tokenizeForwarded(phpTrim(h))
	var out []map[string]string
	for _, elem := range groupBy(items, ',') {
		m := map[string]string{}
		for _, part := range groupBy(elem, ';') {
			name, value := nameValue(part)
			m[lowerASCIIString(name)] = value
		}
		out = append(out, m)
	}
	return out
}

// groupBy splits items at the separator sep. Empty groups are dropped, as
// groupParts does.
func groupBy(items []fwdItem, sep byte) [][]fwdItem {
	var groups [][]fwdItem
	var cur []fwdItem
	for _, it := range items {
		if it.sep == sep {
			if len(cur) > 0 {
				groups = append(groups, cur)
			}
			cur = nil
			continue
		}
		cur = append(cur, it)
	}
	if len(cur) > 0 {
		groups = append(groups, cur)
	}
	return groups
}

// nameValue is the last level of groupParts: the text before the first "="
// is the name, the rest is the value.
func nameValue(part []fwdItem) (string, string) {
	var name, value strings.Builder
	hasValue := false
	for _, it := range part {
		switch {
		case !hasValue && it.sep != 0:
			hasValue = true
		case hasValue:
			value.WriteString(unquote(it.raw))
		default:
			name.WriteString(unquote(it.raw))
		}
	}
	if !hasValue {
		return name.String(), "1"
	}
	return name.String(), value.String()
}

// unquote is HeaderUtils::unquote: preg_replace('/\\\\(.)|"/', '$1', $s).
func unquote(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		switch {
		case s[i] == '\\' && i+1 < len(s) && s[i+1] != '\n':
			b.WriteByte(s[i+1])
			i++
		case s[i] == '"':
		default:
			b.WriteByte(s[i])
		}
	}
	return b.String()
}

func isPCRESpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\v' || c == '\f' || c == '\r'
}

func isFwdSep(c byte) bool { return c == ',' || c == ';' || c == '=' }

// tokenizeForwarded copies the preg_match_all of HeaderUtils::split. A
// token is a run of quoted strings, plain characters and inner whitespace.
// A separator takes the whitespace around it.
func tokenizeForwarded(s string) []fwdItem {
	var items []fwdItem
	i := 0
	for i < len(s) {
		// Separator with the whitespace around it.
		j := i
		for j < len(s) && isPCRESpace(s[j]) {
			j++
		}
		if j < len(s) && isFwdSep(s[j]) {
			k := j + 1
			for k < len(s) && isPCRESpace(s[k]) {
				k++
			}
			items = append(items, fwdItem{sep: s[j], raw: s[i:k]})
			i = k
			continue
		}
		if j > i {
			// Whitespace that ends the value or comes before nothing: skip.
			i = j
			continue
		}
		// Token.
		start := i
		for i < len(s) {
			c := s[i]
			if c == '"' {
				i++
				for i < len(s) && s[i] != '"' {
					if s[i] == '\\' {
						i++ // the escaped character, or the end of the string
					}
					if i < len(s) {
						i++
					}
				}
				if i < len(s) {
					i++ // closing quote
				}
				continue
			}
			if isFwdSep(c) {
				break
			}
			if isPCRESpace(c) {
				k := i
				for k < len(s) && isPCRESpace(s[k]) {
					k++
				}
				if k == len(s) || isFwdSep(s[k]) {
					break
				}
				i = k
				continue
			}
			i++
		}
		items = append(items, fwdItem{raw: s[start:i]})
	}
	return items
}
