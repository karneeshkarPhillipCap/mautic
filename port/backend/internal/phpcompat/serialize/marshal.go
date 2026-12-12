package serialize

import (
	"errors"
	"fmt"
	"math"
	"strconv"
)

// Marshal returns the bytes PHP serialize() gives for v (PHP 8.4,
// serialize_precision=-1).
//
// An *Object that occurs again is written as "r:N;", as PHP does for the
// same object instance. An *Array that occurs again is written in full,
// because PHP arrays are values. The exception is an *Array that Decode
// shared for an "R:" reference: Marshal writes it again as "R:N;", so the
// output does not grow past the input. Marshal returns an error for a nil
// Value, a nil pointer, or an *Array that contains itself.
func Marshal(v Value) ([]byte, error) {
	m := marshaler{objects: map[*Object]int{}, refs: map[*Array]int{}, path: map[*Array]bool{}}
	if err := m.value(v); err != nil {
		return nil, err
	}
	return m.buf, nil
}

type marshaler struct {
	buf []byte
	// n counts the values written so far, as php_add_var_hash does.
	// r:N refers to this number.
	n       int
	objects map[*Object]int
	refs    map[*Array]int
	path    map[*Array]bool
}

func (m *marshaler) value(v Value) error {
	if a, ok := v.(*Array); ok && a != nil && a.ref {
		// PHP does not count an R: value as a slot.
		if n, seen := m.refs[a]; seen {
			m.buf = append(m.buf, "R:"...)
			m.buf = strconv.AppendInt(m.buf, int64(n), 10)
			m.buf = append(m.buf, ';')
			return nil
		}
		m.refs[a] = m.n + 1
	}
	m.n++
	switch x := v.(type) {
	case Null:
		m.buf = append(m.buf, "N;"...)
	case Bool:
		if x {
			m.buf = append(m.buf, "b:1;"...)
		} else {
			m.buf = append(m.buf, "b:0;"...)
		}
	case Int:
		m.buf = append(m.buf, "i:"...)
		m.buf = strconv.AppendInt(m.buf, int64(x), 10)
		m.buf = append(m.buf, ';')
	case Float:
		m.buf = append(m.buf, "d:"...)
		m.buf = AppendFloat(m.buf, float64(x))
		m.buf = append(m.buf, ';')
	case String:
		m.str(string(x))
	case *Array:
		if x == nil {
			return errors.New("serialize: nil *Array")
		}
		if m.path[x] {
			return errors.New("serialize: *Array contains itself")
		}
		m.path[x] = true
		m.buf = append(m.buf, "a:"...)
		m.buf = strconv.AppendInt(m.buf, int64(x.Len()), 10)
		m.buf = append(m.buf, ":{"...)
		for k, e := range x.All() {
			if k.isStr {
				m.str(k.str)
			} else {
				m.buf = append(m.buf, "i:"...)
				m.buf = strconv.AppendInt(m.buf, k.num, 10)
				m.buf = append(m.buf, ';')
			}
			if err := m.value(e); err != nil {
				return err
			}
		}
		m.buf = append(m.buf, '}')
		delete(m.path, x)
	case *Object:
		if x == nil {
			return errors.New("serialize: nil *Object")
		}
		if n, ok := m.objects[x]; ok {
			m.buf = append(m.buf, "r:"...)
			m.buf = strconv.AppendInt(m.buf, int64(n), 10)
			m.buf = append(m.buf, ';')
			return nil
		}
		m.objects[x] = m.n
		m.buf = append(m.buf, "O:"...)
		m.buf = strconv.AppendInt(m.buf, int64(len(x.Class)), 10)
		m.buf = append(m.buf, ":\""...)
		m.buf = append(m.buf, x.Class...)
		m.buf = append(m.buf, "\":"...)
		m.buf = strconv.AppendInt(m.buf, int64(len(x.Props)), 10)
		m.buf = append(m.buf, ":{"...)
		for _, p := range x.Props {
			m.str(p.Name)
			if err := m.value(p.Value); err != nil {
				return err
			}
		}
		m.buf = append(m.buf, '}')
	case nil:
		return errors.New("serialize: nil Value")
	default:
		return fmt.Errorf("serialize: unsupported Value type %T", v)
	}
	return nil
}

func (m *marshaler) str(s string) {
	m.buf = append(m.buf, "s:"...)
	m.buf = strconv.AppendInt(m.buf, int64(len(s)), 10)
	m.buf = append(m.buf, ":\""...)
	m.buf = append(m.buf, s...)
	m.buf = append(m.buf, "\";"...)
}

// AppendFloat appends f as PHP writes a float with serialize_precision=-1
// (smart_str_append_double with zend_gcvt, precision 17, dtoa mode 0):
// the shortest digits that round-trip, in plain form when the decimal
// exponent is in [-4, 16], else in the form "1.5E+25".
// It does not add ".0" to integral values: 1.0 gives "1".
func AppendFloat(dst []byte, f float64) []byte {
	switch {
	case math.IsNaN(f):
		return append(dst, "NAN"...)
	case math.IsInf(f, 1):
		return append(dst, "INF"...)
	case math.IsInf(f, -1):
		return append(dst, "-INF"...)
	}
	// 'e' with precision -1 gives the shortest round-trip digits:
	// [-]d[.ddd]e(+|-)XX
	var tmp [32]byte
	e := strconv.AppendFloat(tmp[:0], f, 'e', -1, 64)
	neg := e[0] == '-'
	if neg {
		e = e[1:]
	}
	ePos := 0
	for e[ePos] != 'e' {
		ePos++
	}
	exp, _ := strconv.Atoi(string(e[ePos+1:]))
	digits := make([]byte, 0, 17)
	for _, c := range e[:ePos] {
		if c != '.' {
			digits = append(digits, c)
		}
	}
	// decpt is the dtoa decimal point position: f = 0.DIGITS * 10^decpt.
	decpt := exp + 1
	if neg {
		dst = append(dst, '-')
	}
	const precision = 17
	if decpt < -3 || decpt > precision {
		dst = append(dst, digits[0], '.')
		if len(digits) > 1 {
			dst = append(dst, digits[1:]...)
		} else {
			dst = append(dst, '0')
		}
		dst = append(dst, 'E')
		if exp < 0 {
			dst = append(dst, '-')
			exp = -exp
		} else {
			dst = append(dst, '+')
		}
		return strconv.AppendInt(dst, int64(exp), 10)
	}
	if decpt <= 0 {
		dst = append(dst, '0', '.')
		for range -decpt {
			dst = append(dst, '0')
		}
		return append(dst, digits...)
	}
	if len(digits) <= decpt {
		dst = append(dst, digits...)
		for range decpt - len(digits) {
			dst = append(dst, '0')
		}
		return dst
	}
	dst = append(dst, digits[:decpt]...)
	dst = append(dst, '.')
	return append(dst, digits[decpt:]...)
}
