package config

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// This file copies the PHP 8.4 conversions that the config code depends on:
// float to string, string to number, filter_var, json_encode and json_decode.
// Each rule was checked against php 8.4 in the reference container.

// phpGcvt formats f as zend_gcvt does. precision is the number of
// significant digits (14 for a string cast, 17 for json_encode). shortest
// selects the shortest round-trip digits (serialize_precision=-1).
func phpGcvt(f float64, precision int, expChar byte) string {
	return gcvt(f, precision, expChar, false)
}

func gcvt(f float64, precision int, expChar byte, shortest bool) string {
	switch {
	case math.IsNaN(f):
		return "NAN"
	case math.IsInf(f, 1):
		return "INF"
	case math.IsInf(f, -1):
		return "-INF"
	}
	neg := math.Signbit(f)
	a := math.Abs(f)
	var e string
	if shortest {
		e = strconv.FormatFloat(a, 'e', -1, 64)
	} else {
		e = strconv.FormatFloat(a, 'e', precision-1, 64)
	}
	mant, exp, _ := strings.Cut(e, "e")
	digits := strings.TrimRight(strings.Replace(mant, ".", "", 1), "0")
	if digits == "" {
		digits = "0"
	}
	x, _ := strconv.Atoi(exp)
	decpt := x + 1
	if a == 0 {
		decpt = 1
	}
	var b strings.Builder
	if neg {
		b.WriteByte('-')
	}
	switch {
	case (decpt < 0 && decpt < -3) || (decpt >= 0 && decpt > precision):
		// Exponential format, for example 1.0E+25.
		d := decpt - 1
		sign := byte('+')
		if d < 0 {
			sign = '-'
			d = -d
		}
		b.WriteByte(digits[0])
		b.WriteByte('.')
		if len(digits) == 1 {
			b.WriteByte('0')
		} else {
			b.WriteString(digits[1:])
		}
		b.WriteByte(expChar)
		b.WriteByte(sign)
		b.WriteString(strconv.Itoa(d))
	case decpt < 0:
		b.WriteString("0.")
		b.WriteString(strings.Repeat("0", -decpt))
		b.WriteString(digits)
	default:
		for i := 0; i < decpt; i++ {
			if i < len(digits) {
				b.WriteByte(digits[i])
			} else {
				b.WriteByte('0')
			}
		}
		if decpt < len(digits) {
			if decpt == 0 {
				b.WriteByte('0')
			}
			b.WriteByte('.')
			b.WriteString(digits[decpt:])
		}
	}
	return b.String()
}

// isPHPSpace is the white space set of is_numeric_string and the (int) cast.
func isPHPSpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\v' || c == '\f'
}

// numericPrefix reads a PHP numeric string prefix. It returns isFloat, the
// int or float value, and whole=true when only white space follows the
// number. ok is false when the string does not start with a number.
func numericPrefix(s string) (isFloat bool, i int64, f float64, whole, ok bool) {
	p := 0
	for p < len(s) && isPHPSpace(s[p]) {
		p++
	}
	start := p
	if p < len(s) && (s[p] == '+' || s[p] == '-') {
		p++
	}
	intDigits := 0
	for p < len(s) && isDigit(s[p]) {
		p++
		intDigits++
	}
	fracDigits := 0
	dot := false
	if p < len(s) && s[p] == '.' {
		q := p + 1
		for q < len(s) && isDigit(s[q]) {
			q++
			fracDigits++
		}
		if intDigits > 0 || fracDigits > 0 {
			dot = true
			p = q
		}
	}
	if intDigits == 0 && fracDigits == 0 {
		return false, 0, 0, false, false
	}
	hasExp := false
	if p < len(s) && (s[p] == 'e' || s[p] == 'E') {
		q := p + 1
		if q < len(s) && (s[q] == '+' || s[q] == '-') {
			q++
		}
		if q < len(s) && isDigit(s[q]) {
			for q < len(s) && isDigit(s[q]) {
				q++
			}
			hasExp = true
			p = q
		}
	}
	num := s[start:p]
	rest := s[p:]
	whole = strings.TrimLeft(rest, " \t\n\r\v\f") == ""
	if !dot && !hasExp {
		if v, err := strconv.ParseInt(num, 10, 64); err == nil {
			return false, v, 0, whole, true
		}
	}
	v, _ := strconv.ParseFloat(num, 64) // a range error gives ±Inf or 0, as strtod does
	return true, 0, v, whole, true
}

// phpIntCast is the PHP (int) cast.
func phpIntCast(v Value) int64 {
	switch x := v.(type) {
	case nil:
		return 0
	case bool:
		if x {
			return 1
		}
		return 0
	case int64:
		return x
	case float64:
		return floatToIntModular(x)
	case string:
		isF, i, f, _, ok := numericPrefix(x)
		if !ok {
			return 0
		}
		if isF {
			return floatToIntCap(f)
		}
		return i
	case *Array:
		if x.Len() > 0 {
			return 1
		}
		return 0
	}
	return 0
}

// floatToIntModular is zend_dval_to_lval: out of range values wrap modulo 2^64.
func floatToIntModular(f float64) int64 {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return 0
	}
	if f >= -9223372036854775808.0 && f < 9223372036854775808.0 {
		return int64(f)
	}
	two64 := 18446744073709551616.0
	m := math.Mod(math.Trunc(f), two64)
	if m < 0 {
		m += two64
	}
	if m >= 9223372036854775808.0 {
		m -= two64
	}
	return int64(m)
}

// floatToIntCap is zend_dval_to_lval_cap, used for numeric strings.
func floatToIntCap(f float64) int64 {
	switch {
	case math.IsNaN(f) || math.IsInf(f, 0):
		return 0
	case f >= 9223372036854775808.0:
		return math.MaxInt64
	case f < -9223372036854775808.0:
		return math.MinInt64
	}
	return int64(f)
}

// filterTrim is the trim of ext/filter (PHP_FILTER_TRIM_DEFAULT).
func filterTrim(s string) string {
	return strings.Trim(s, " \t\r\v\n")
}

// filterBool is filter_var($s, FILTER_VALIDATE_BOOL) without
// FILTER_NULL_ON_FAILURE: anything that is not a true word gives false.
func filterBool(s string) bool {
	switch strings.ToLower(filterTrim(s)) {
	case "1", "true", "on", "yes":
		return true
	}
	return false
}

// filterInt is filter_var($s, FILTER_VALIDATE_INT).
func filterInt(s string) (int64, bool) {
	t := filterTrim(s)
	if t == "" {
		return 0, false
	}
	d := t
	if d[0] == '+' || d[0] == '-' {
		d = d[1:]
	}
	if d == "" {
		return 0, false
	}
	for i := 0; i < len(d); i++ {
		if !isDigit(d[i]) {
			return 0, false
		}
	}
	if len(d) > 1 && d[0] == '0' {
		return 0, false
	}
	v, err := strconv.ParseInt(strings.TrimPrefix(t, "+"), 10, 64)
	if err != nil {
		return 0, false
	}
	return v, true
}

// filterFloat is filter_var($s, FILTER_VALIDATE_FLOAT) with the default '.' decimal.
func filterFloat(s string) (float64, bool) {
	t := filterTrim(s)
	p := 0
	if p < len(t) && (t[p] == '+' || t[p] == '-') {
		p++
	}
	n := 0
	for p < len(t) && isDigit(t[p]) {
		p++
		n++
	}
	if p < len(t) && t[p] == '.' {
		p++
		for p < len(t) && isDigit(t[p]) {
			p++
			n++
		}
	}
	if n == 0 {
		return 0, false
	}
	if p < len(t) && (t[p] == 'e' || t[p] == 'E') {
		p++
		if p < len(t) && (t[p] == '+' || t[p] == '-') {
			p++
		}
		m := 0
		for p < len(t) && isDigit(t[p]) {
			p++
			m++
		}
		if m == 0 {
			return 0, false
		}
	}
	if p != len(t) {
		return 0, false
	}
	v, err := strconv.ParseFloat(t, 64)
	if err != nil || math.IsInf(v, 0) {
		return 0, false
	}
	return v, true
}

// ErrJSONEncode is returned when json_encode would return false.
var ErrJSONEncode = errors.New("json_encode failed")

// JSONEncode is json_encode($v) with default flags: "/" is escaped, non
// ASCII is written as \uXXXX, floats use the shortest form.
func JSONEncode(v Value) (string, error) {
	var b strings.Builder
	if err := jsonEncode(&b, v, 0); err != nil {
		return "", err
	}
	return b.String(), nil
}

func jsonEncode(b *strings.Builder, v Value, depth int) error {
	if depth > 512 {
		return fmt.Errorf("%w: maximum depth exceeded", ErrJSONEncode)
	}
	switch x := v.(type) {
	case nil:
		b.WriteString("null")
	case bool:
		if x {
			b.WriteString("true")
		} else {
			b.WriteString("false")
		}
	case int64:
		b.WriteString(strconv.FormatInt(x, 10))
	case float64:
		if math.IsInf(x, 0) || math.IsNaN(x) {
			return fmt.Errorf("%w: Inf and NaN cannot be JSON encoded", ErrJSONEncode)
		}
		b.WriteString(gcvt(x, 17, 'e', true))
	case string:
		return jsonString(b, x)
	case *Array:
		if x.IsList() {
			b.WriteByte('[')
			for i, e := range x.vals {
				if i > 0 {
					b.WriteByte(',')
				}
				if err := jsonEncode(b, e, depth+1); err != nil {
					return err
				}
			}
			b.WriteByte(']')
			return nil
		}
		b.WriteByte('{')
		for i, k := range x.keys {
			if i > 0 {
				b.WriteByte(',')
			}
			if err := jsonString(b, k.String()); err != nil {
				return err
			}
			b.WriteByte(':')
			if err := jsonEncode(b, x.vals[i], depth+1); err != nil {
				return err
			}
		}
		b.WriteByte('}')
	default:
		return fmt.Errorf("%w: type %s", ErrJSONEncode, TypeName(v))
	}
	return nil
}

func jsonString(b *strings.Builder, s string) error {
	if !utf8.ValidString(s) {
		return fmt.Errorf("%w: malformed UTF-8 characters", ErrJSONEncode)
	}
	const hex = "0123456789abcdef"
	u := func(r uint16) {
		b.WriteString(`\u`)
		b.WriteByte(hex[r>>12&0xF])
		b.WriteByte(hex[r>>8&0xF])
		b.WriteByte(hex[r>>4&0xF])
		b.WriteByte(hex[r&0xF])
	}
	b.WriteByte('"')
	for _, r := range s {
		switch {
		case r == '"':
			b.WriteString(`\"`)
		case r == '\\':
			b.WriteString(`\\`)
		case r == '/':
			b.WriteString(`\/`)
		case r == '\b':
			b.WriteString(`\b`)
		case r == '\f':
			b.WriteString(`\f`)
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\r':
			b.WriteString(`\r`)
		case r == '\t':
			b.WriteString(`\t`)
		case r < 0x20:
			u(uint16(r))
		case r < 0x80:
			b.WriteRune(r)
		case r >= 0x10000:
			r1, r2 := utf16.EncodeRune(r)
			u(uint16(r1))
			u(uint16(r2))
		default:
			u(uint16(r))
		}
	}
	b.WriteByte('"')
	return nil
}

// JSONDecode is json_decode($s, true). Objects become arrays with PHP key
// rules ("8" becomes the int key 8), ints that do not fit become floats.
func JSONDecode(s string) (Value, error) {
	if !utf8.ValidString(s) {
		return nil, errors.New("Malformed UTF-8 characters, possibly incorrectly encoded")
	}
	d := &jsonDecoder{s: s}
	d.ws()
	v, err := d.value(0)
	if err != nil {
		return nil, err
	}
	d.ws()
	if d.p != len(d.s) {
		return nil, errors.New("Syntax error")
	}
	return v, nil
}

type jsonDecoder struct {
	s string
	p int
}

var errJSONSyntax = errors.New("Syntax error")

func (d *jsonDecoder) ws() {
	for d.p < len(d.s) && (d.s[d.p] == ' ' || d.s[d.p] == '\t' || d.s[d.p] == '\n' || d.s[d.p] == '\r') {
		d.p++
	}
}

func (d *jsonDecoder) lit(word string) bool {
	if strings.HasPrefix(d.s[d.p:], word) {
		d.p += len(word)
		return true
	}
	return false
}

func (d *jsonDecoder) value(depth int) (Value, error) {
	// PHP's default depth is 512: nesting deeper than that is an error.
	if depth >= 512 {
		return nil, errors.New("Maximum stack depth exceeded")
	}
	if d.p >= len(d.s) {
		return nil, errJSONSyntax
	}
	switch c := d.s[d.p]; {
	case c == '{':
		d.p++
		out := NewArray()
		d.ws()
		if d.p < len(d.s) && d.s[d.p] == '}' {
			d.p++
			return out, nil
		}
		for {
			d.ws()
			if d.p >= len(d.s) || d.s[d.p] != '"' {
				return nil, errJSONSyntax
			}
			k, err := d.str()
			if err != nil {
				return nil, err
			}
			d.ws()
			if d.p >= len(d.s) || d.s[d.p] != ':' {
				return nil, errJSONSyntax
			}
			d.p++
			d.ws()
			v, err := d.value(depth + 1)
			if err != nil {
				return nil, err
			}
			out.SetStr(k, v)
			d.ws()
			if d.p < len(d.s) && d.s[d.p] == ',' {
				d.p++
				continue
			}
			if d.p < len(d.s) && d.s[d.p] == '}' {
				d.p++
				return out, nil
			}
			return nil, errJSONSyntax
		}
	case c == '[':
		d.p++
		out := NewArray()
		d.ws()
		if d.p < len(d.s) && d.s[d.p] == ']' {
			d.p++
			return out, nil
		}
		for {
			d.ws()
			v, err := d.value(depth + 1)
			if err != nil {
				return nil, err
			}
			out.Append(v)
			d.ws()
			if d.p < len(d.s) && d.s[d.p] == ',' {
				d.p++
				continue
			}
			if d.p < len(d.s) && d.s[d.p] == ']' {
				d.p++
				return out, nil
			}
			return nil, errJSONSyntax
		}
	case c == '"':
		return d.str()
	case c == 't':
		if d.lit("true") {
			return true, nil
		}
	case c == 'f':
		if d.lit("false") {
			return false, nil
		}
	case c == 'n':
		if d.lit("null") {
			return nil, nil
		}
	case c == '-' || isDigit(c):
		return d.number()
	}
	return nil, errJSONSyntax
}

func (d *jsonDecoder) number() (Value, error) {
	start := d.p
	if d.s[d.p] == '-' {
		d.p++
	}
	if d.p >= len(d.s) || !isDigit(d.s[d.p]) {
		return nil, errJSONSyntax
	}
	if d.s[d.p] == '0' {
		d.p++
	} else {
		for d.p < len(d.s) && isDigit(d.s[d.p]) {
			d.p++
		}
	}
	isFloat := false
	if d.p < len(d.s) && d.s[d.p] == '.' {
		d.p++
		if d.p >= len(d.s) || !isDigit(d.s[d.p]) {
			return nil, errJSONSyntax
		}
		for d.p < len(d.s) && isDigit(d.s[d.p]) {
			d.p++
		}
		isFloat = true
	}
	if d.p < len(d.s) && (d.s[d.p] == 'e' || d.s[d.p] == 'E') {
		d.p++
		if d.p < len(d.s) && (d.s[d.p] == '+' || d.s[d.p] == '-') {
			d.p++
		}
		if d.p >= len(d.s) || !isDigit(d.s[d.p]) {
			return nil, errJSONSyntax
		}
		for d.p < len(d.s) && isDigit(d.s[d.p]) {
			d.p++
		}
		isFloat = true
	}
	text := d.s[start:d.p]
	if !isFloat {
		if i, err := strconv.ParseInt(text, 10, 64); err == nil {
			return i, nil
		}
	}
	f, _ := strconv.ParseFloat(text, 64)
	return f, nil
}

func (d *jsonDecoder) str() (string, error) {
	d.p++ // opening quote
	var b strings.Builder
	for d.p < len(d.s) {
		c := d.s[d.p]
		switch {
		case c == '"':
			d.p++
			return b.String(), nil
		case c < 0x20:
			return "", errors.New("Control character error, possibly incorrectly encoded")
		case c == '\\':
			if d.p+1 >= len(d.s) {
				return "", errJSONSyntax
			}
			e := d.s[d.p+1]
			d.p += 2
			switch e {
			case '"', '\\', '/':
				b.WriteByte(e)
			case 'b':
				b.WriteByte('\b')
			case 'f':
				b.WriteByte('\f')
			case 'n':
				b.WriteByte('\n')
			case 'r':
				b.WriteByte('\r')
			case 't':
				b.WriteByte('\t')
			case 'u':
				r1, ok := d.hex4()
				if !ok {
					return "", errJSONSyntax
				}
				switch {
				case utf16.IsSurrogate(rune(r1)) && r1 < 0xDC00:
					if !strings.HasPrefix(d.s[d.p:], `\u`) {
						return "", errors.New("Single unpaired UTF-16 surrogate in unicode escape")
					}
					d.p += 2
					r2, ok := d.hex4()
					if !ok {
						return "", errJSONSyntax
					}
					if r2 < 0xDC00 || r2 > 0xDFFF {
						return "", errors.New("Single unpaired UTF-16 surrogate in unicode escape")
					}
					b.WriteRune(utf16.DecodeRune(rune(r1), rune(r2)))
				case utf16.IsSurrogate(rune(r1)):
					return "", errors.New("Single unpaired UTF-16 surrogate in unicode escape")
				default:
					b.WriteRune(rune(r1))
				}
			default:
				return "", errJSONSyntax
			}
		default:
			b.WriteByte(c)
			d.p++
		}
	}
	return "", errJSONSyntax
}

func (d *jsonDecoder) hex4() (uint16, bool) {
	if d.p+4 > len(d.s) {
		return 0, false
	}
	var r uint16
	for i := 0; i < 4; i++ {
		c := d.s[d.p+i]
		if !isHex(c) {
			return 0, false
		}
		r = r<<4 | uint16(hexVal(c))
	}
	d.p += 4
	return r, true
}
