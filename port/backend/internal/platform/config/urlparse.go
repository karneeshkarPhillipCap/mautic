package config

import "strings"

// phpURL is the result of PHP's parse_url(). A field is set only when
// PHP returns that key.
type phpURL struct {
	Scheme, Host, User, Pass, Path, Query, Fragment *string
	Port                                            *int64
}

// parseURL copies php_url_parse_ex2 from PHP 8.4 ext/standard/url.c.
// ok is false where parse_url() returns false.
func parseURL(str string) (u phpURL, ok bool) {
	set := func(s string) *string { c := replaceControlChars(s); return &c }
	ue := len(str)
	s := 0
	e := strings.IndexByte(str, ':')
	hasPort := false

	parsePort := func() (next string) {
		// p = e+1; read up to 5 digits.
		p := e + 1
		pp := p
		for pp < ue && pp-p < 6 && isDigit(str[pp]) {
			pp++
		}
		switch {
		case pp-p > 0 && pp-p < 6 && (pp == ue || str[pp] == '/'):
			port, okp := strtol(str[p:pp])
			if !okp || port < 0 || port > 65535 {
				return "fail"
			}
			hasPort = true
			u.Port = &port
			if s+1 < ue && str[s] == '/' && str[s+1] == '/' {
				s += 2
			}
			return "host"
		case p == pp && pp == ue:
			return "fail"
		case s+1 < ue && str[s] == '/' && str[s+1] == '/':
			s += 2
			return "host"
		}
		return "path"
	}

	step := "host"
	switch {
	case e > 0:
		valid := true
		for p := s; p < e; p++ {
			c := str[p]
			if !isAlpha(c) && !isDigit(c) && c != '+' && c != '.' && c != '-' {
				valid = false
				break
			}
		}
		if !valid {
			q := strings.IndexByte(str, '?')
			if q < 0 {
				q = ue
			}
			switch {
			case e+1 < ue && e < q:
				step = parsePort()
			case s+1 < ue && str[s] == '/' && str[s+1] == '/':
				s += 2
				step = "host"
			default:
				step = "path"
			}
			break
		}
		if e+1 == ue {
			u.Scheme = set(str[s:e])
			return u, true
		}
		if str[e+1] != '/' {
			p := e + 1
			for p < ue && isDigit(str[p]) {
				p++
			}
			if (p == ue || str[p] == '/') && p-e < 7 {
				step = parsePort()
				break
			}
			u.Scheme = set(str[s:e])
			s = e + 1
			step = "path"
			break
		}
		u.Scheme = set(str[s:e])
		if e+2 < ue && str[e+2] == '/' {
			s = e + 3
			if strings.EqualFold(*u.Scheme, "file") && e+3 < ue && str[e+3] == '/' {
				if e+5 < ue && str[e+5] == ':' {
					s = e + 4
				}
				step = "path"
			}
		} else {
			s = e + 1
			step = "path"
		}
	case e == 0:
		step = parsePort()
	case s+1 < ue && str[s] == '/' && str[s+1] == '/':
		s += 2
	default:
		step = "path"
	}
	if step == "fail" {
		return phpURL{}, false
	}

	if step == "host" {
		e = s + strings.IndexAny(str[s:], "/?#")
		if e < s {
			e = ue
		}
		if at := strings.LastIndexByte(str[s:e], '@'); at >= 0 {
			at += s
			if c := strings.IndexByte(str[s:at], ':'); c >= 0 {
				u.User = set(str[s : s+c])
				u.Pass = set(str[s+c+1 : at])
			} else {
				u.User = set(str[s:at])
			}
			s = at + 1
		}
		p := -1
		if !(s < ue && str[s] == '[' && e > 0 && str[e-1] == ']') {
			if c := strings.LastIndexByte(str[s:e], ':'); c >= 0 {
				p = s + c
			}
		}
		if p >= 0 {
			if !hasPort {
				d := str[p+1 : e]
				if len(d) > 5 {
					return phpURL{}, false
				}
				if len(d) > 0 {
					port, okp := strtol(d)
					if !okp || port < 0 || port > 65535 {
						return phpURL{}, false
					}
					hasPort = true
					u.Port = &port
				}
			}
		} else {
			p = e
		}
		if p-s < 1 {
			return phpURL{}, false
		}
		u.Host = set(str[s:p])
		if e == ue {
			return u, true
		}
		s = e
	}

	// just_path
	e = ue
	if h := strings.IndexByte(str[s:e], '#'); h >= 0 {
		h += s
		u.Fragment = set(str[h+1 : e])
		e = h
	}
	if q := strings.IndexByte(str[s:e], '?'); q >= 0 {
		q += s
		u.Query = set(str[q+1 : e])
		e = q
	}
	if s < e || s == ue {
		u.Path = set(str[s:e])
	}
	return u, true
}

// strtol is C strtol in base 10 that must read at least one digit.
func strtol(s string) (int64, bool) {
	i := 0
	for i < len(s) && isPHPSpace(s[i]) {
		i++
	}
	neg := false
	if i < len(s) && (s[i] == '+' || s[i] == '-') {
		neg = s[i] == '-'
		i++
	}
	start := i
	var n int64
	for i < len(s) && isDigit(s[i]) {
		if n < 1<<40 {
			n = n*10 + int64(s[i]-'0')
		}
		i++
	}
	if i == start {
		return 0, false
	}
	if neg {
		n = -n
	}
	return n, true
}

func isAlpha(c byte) bool { return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') }

// replaceControlChars is php_replace_controlchars: each ASCII control
// character becomes "_".
func replaceControlChars(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c < 0x20 || c == 0x7f {
			b[i] = '_'
		}
	}
	return string(b)
}
