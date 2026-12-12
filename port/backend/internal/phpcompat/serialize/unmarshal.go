package serialize

import (
	"errors"
	"fmt"
	"math"
	"strconv"
)

// MaxDepth is PHP's default unserialize_max_depth.
const MaxDepth = 4096

// SyntaxError means unserialize() returns false for the input.
type SyntaxError struct {
	Offset int    // byte offset of the value that failed
	Msg    string // reason, for logs only
}

func (e *SyntaxError) Error() string {
	return fmt.Sprintf("serialize: error at offset %d: %s", e.Offset, e.Msg)
}

// ErrCycle is returned when an R: reference makes an array contain itself.
// PHP accepts this and builds a recursive array. Go does not, because no
// Mautic code writes such data and a recursive *Array cannot be marshaled.
var ErrCycle = errors.New("serialize: R: reference makes an array contain itself")

// Warning is a warning that PHP raises while unserialize() still returns a value.
// Mautic's ArrayType turns any warning into an empty array, so callers must see them.
type Warning struct {
	Kind   WarningKind
	Offset int
}

// WarningKind names one PHP warning.
type WarningKind int

const (
	// WarnExtraData is "Extra data starting at offset N of M bytes":
	// bytes follow the top-level value.
	WarnExtraData WarningKind = iota + 1
	// WarnIntRange is "Numerical result out of range": an i: value or key
	// is out of the int64 range and PHP clamps it.
	WarnIntRange
	// WarnNoUnserializer is "Class __PHP_Incomplete_Class has no unserializer":
	// a C: value. PHP gives an incomplete object with no properties.
	WarnNoUnserializer
	// DeprecatedSFormat is the PHP 8.4 E_DEPRECATED "Unserializing the 'S'
	// format is deprecated", raised once for each S: string. It is a
	// deprecation, not a warning: Mautic's ArrayType lets it through.
	DeprecatedSFormat
)

// IsDeprecation reports whether PHP raises w as E_DEPRECATED, not as a warning.
func (w Warning) IsDeprecation() bool { return w.Kind == DeprecatedSFormat }

func (w Warning) String() string {
	switch w.Kind {
	case WarnExtraData:
		return fmt.Sprintf("Extra data starting at offset %d", w.Offset)
	case WarnIntRange:
		return fmt.Sprintf("Numerical result out of range at offset %d", w.Offset)
	case WarnNoUnserializer:
		return fmt.Sprintf("Class __PHP_Incomplete_Class has no unserializer at offset %d", w.Offset)
	case DeprecatedSFormat:
		return fmt.Sprintf("Unserializing the 'S' format is deprecated at offset %d", w.Offset)
	}
	return fmt.Sprintf("warning %d at offset %d", int(w.Kind), w.Offset)
}

// Decode parses data as unserialize($data, ['allowed_classes' => false]) does
// in PHP 8.4 with unserialize_max_depth=4096.
//
// err is non-nil exactly when PHP returns false because of an error (then
// err is a *SyntaxError), or when the data builds a recursive array (ErrCycle).
// Note that the valid input "b:0;" gives Bool(false) and no error.
// warnings lists the PHP warnings and deprecations for a value that PHP
// still returns, in the order PHP raises them.
//
// Each object comes back as *Object with its serialized class name, as an
// __PHP_Incomplete_Class would carry it. An object that "r:" or "R:" refers
// to again is the same *Object pointer. An array that "R:" refers to again is
// the same *Array pointer, and Marshal writes it again as "R:N;". So a walk
// of the result as a tree can visit one *Array many times: do not expand it
// into a tree of copies, because a small input can then become very large.
// A scalar that "R:" refers to is copied.
func Decode(data []byte) (v Value, warnings []Warning, err error) {
	d := decoder{data: data, inProgress: map[*Array]bool{}}
	if len(data) == 0 {
		return nil, nil, &SyntaxError{0, "empty input"}
	}
	top := &location{top: true}
	if err := d.value(top); err != nil {
		return nil, nil, err
	}
	d.finishObjects()
	if d.pos < len(data) {
		d.warn(WarnExtraData, d.pos)
	}
	return top.topVal, d.warnings, nil
}

// Unmarshal is Decode that also fails on any warning.
// Use it for data that Go itself wrote.
func Unmarshal(data []byte) (Value, error) {
	v, w, err := Decode(data)
	if err != nil {
		return nil, err
	}
	if len(w) > 0 {
		return nil, fmt.Errorf("serialize: %s", w[0])
	}
	return v, nil
}

const magicProp = "__PHP_Incomplete_Class_Name"

// location is where a parsed value is stored: the top level, an array
// entry, or an object property. PHP's r:/R: slots point to locations, so a
// later duplicate key changes what an earlier slot sees.
type location struct {
	top    bool
	topVal Value
	arr    *Array
	key    Key
	obj    *objState
	prop   string
}

func (l *location) get() Value {
	switch {
	case l.top:
		return l.topVal
	case l.arr != nil:
		v, _ := l.arr.Get(l.key)
		return v
	default:
		i, ok := l.obj.index[l.prop]
		if !ok {
			return nil
		}
		return l.obj.obj.Props[i].Value
	}
}

func (l *location) set(v Value) {
	switch {
	case l.top:
		l.topVal = v
	case l.arr != nil:
		l.arr.Set(l.key, v)
	default:
		l.obj.set(l.prop, v)
	}
}

func (l *location) same(o *location) bool {
	if l.top || o.top {
		return l == o
	}
	return l.arr == o.arr && l.obj == o.obj && l.key == o.key && l.prop == o.prop
}

// objState tracks the hidden __PHP_Incomplete_Class_Name property, which
// PHP keeps as the first property of every incomplete object.
type objState struct {
	obj   *Object
	index map[string]int
	// refMagic is true when an R: reference touched the magic property.
	// The property then holds a PHP reference, not a string, and PHP's
	// serialize() names the class __PHP_Incomplete_Class.
	refMagic bool
}

func (st *objState) set(name string, v Value) {
	if i, ok := st.index[name]; ok {
		st.obj.Props[i].Value = v
		return
	}
	st.index[name] = len(st.obj.Props)
	st.obj.Props = append(st.obj.Props, Prop{Name: name, Value: v})
}

type decoder struct {
	data       []byte
	pos        int
	depth      int
	slots      []*location
	objects    []*objState
	inProgress map[*Array]bool
	warnings   []Warning
}

func (d *decoder) warn(k WarningKind, off int) {
	d.warnings = append(d.warnings, Warning{Kind: k, Offset: off})
}

func (d *decoder) fail(off int, msg string) error {
	return &SyntaxError{Offset: off, Msg: msg}
}

func (d *decoder) peek(i int) byte {
	if d.pos+i < len(d.data) {
		return d.data[d.pos+i]
	}
	return 0
}

// expect consumes the literal s or fails at start.
func (d *decoder) expect(s string, start int) error {
	if len(d.data)-d.pos < len(s) || string(d.data[d.pos:d.pos+len(s)]) != s {
		return d.fail(start, fmt.Sprintf("expected %q", s))
	}
	d.pos += len(s)
	return nil
}

// uiv parses [0-9]+ with unsigned 64-bit wrap-around, as PHP parse_uiv does.
func (d *decoder) uiv(start int) (uint64, error) {
	begin := d.pos
	var n uint64
	for d.pos < len(d.data) && isDigit(d.data[d.pos]) {
		n = n*10 + uint64(d.data[d.pos]-'0')
		d.pos++
	}
	if d.pos == begin {
		return 0, d.fail(start, "expected digits")
	}
	return n, nil
}

// iv parses [+-]?[0-9]+ as PHP parse_iv2 does: leading zeros are free,
// an out-of-range value is clamped and raises WarnIntRange.
// If needDigit is false, the digits may be absent, which gives 0.
func (d *decoder) iv(start int, needDigit bool) (n int64, overflow bool, err error) {
	neg := false
	if c := d.peek(0); c == '+' || c == '-' {
		neg = c == '-'
		d.pos++
	}
	begin := d.pos
	for d.pos < len(d.data) && d.data[d.pos] == '0' {
		d.pos++
	}
	sig := d.pos
	for d.pos < len(d.data) && isDigit(d.data[d.pos]) {
		d.pos++
	}
	if d.pos == begin && needDigit {
		return 0, false, d.fail(start, "expected digits")
	}
	digits := d.data[sig:d.pos]
	if len(digits) > 19 {
		overflow = true
	} else if len(digits) > 0 {
		u, _ := strconv.ParseUint(string(digits), 10, 64)
		if (!neg && u > math.MaxInt64) || (neg && u > 1<<63) {
			overflow = true
		} else if neg {
			n = int64(-u) // u <= 1<<63; 1<<63 wraps to MinInt64
		} else {
			n = int64(u)
		}
	}
	if overflow {
		if neg {
			n = math.MinInt64
		} else {
			n = math.MaxInt64
		}
	}
	return n, overflow, nil
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

// value parses one value into loc.
// Array keys and property names are parsed by arrayKey, not here, because
// PHP does not count them as r:/R: slots.
func (d *decoder) value(loc *location) error {
	start := d.pos
	if d.pos+1 >= len(d.data) {
		return d.fail(start, "unexpected end of data")
	}
	t := d.data[d.pos]
	sep := byte(':')
	if t == 'N' {
		sep = ';'
	}
	if d.data[d.pos+1] != sep {
		return d.fail(start, "bad type marker")
	}
	if t == 'R' {
		return d.reference(loc, start, true)
	}
	// PHP registers a slot for every value except R: before it parses
	// the value (php_var_unserialize_internal calls var_push first).
	d.slots = append(d.slots, loc)
	switch t {
	case 'N':
		d.pos += 2
		loc.set(Null{})
		return nil
	case 'b':
		d.pos += 2
		c := d.peek(0)
		if (c != '0' && c != '1') || d.peek(1) != ';' {
			return d.fail(start, "bad bool")
		}
		d.pos += 2
		loc.set(Bool(c == '1'))
		return nil
	case 'i':
		d.pos += 2
		n, of, err := d.iv(start, true)
		if err != nil {
			return err
		}
		if err := d.expect(";", start); err != nil {
			return err
		}
		if of {
			d.warn(WarnIntRange, start)
		}
		loc.set(Int(n))
		return nil
	case 'd':
		d.pos += 2
		f, err := d.float(start)
		if err != nil {
			return err
		}
		loc.set(Float(f))
		return nil
	case 's', 'S':
		s, err := d.str(start)
		if err != nil {
			return err
		}
		loc.set(String(s))
		return nil
	case 'a':
		return d.array(loc, start)
	case 'O', 'C':
		return d.object(loc, start, t == 'C')
	case 'r':
		return d.reference(loc, start, false)
	}
	return d.fail(start, "unknown type")
}

// reference handles r:N; and R:N;. N counts from 1 over all non-key values.
func (d *decoder) reference(loc *location, start int, isR bool) error {
	d.pos += 2
	n, err := d.uiv(start)
	if err != nil {
		return err
	}
	if err := d.expect(";", start); err != nil {
		return err
	}
	if n == 0 || n > uint64(len(d.slots)) {
		return d.fail(start, "reference to a missing slot")
	}
	src := d.slots[n-1]
	if src.same(loc) {
		return d.fail(start, "reference to the value that is being written")
	}
	v := src.get()
	if v == nil {
		return d.fail(start, "reference to an undefined value")
	}
	if !isR {
		if _, ok := v.(*Object); !ok {
			return d.fail(start, "r: to a value that is not an object")
		}
	}
	if a, ok := v.(*Array); ok {
		if d.inProgress[a] {
			return ErrCycle
		}
		if isR {
			a.ref = true
		}
	}
	if isR {
		// PHP makes both sides a reference. A reference in the hidden
		// class-name property makes the class __PHP_Incomplete_Class.
		if src.obj != nil && src.prop == magicProp {
			src.obj.refMagic = true
		}
		if loc.obj != nil && loc.prop == magicProp {
			loc.obj.refMagic = true
		}
	}
	loc.set(v)
	return nil
}

func (d *decoder) float(start int) (float64, error) {
	rest := d.data[d.pos:]
	for _, lit := range []string{"NAN;", "INF;", "-INF;"} {
		if len(rest) >= len(lit) && string(rest[:len(lit)]) == lit {
			d.pos += len(lit)
			switch lit {
			case "NAN;":
				return math.NaN(), nil
			case "INF;":
				return math.Inf(1), nil
			}
			return math.Inf(-1), nil
		}
	}
	// [+-]? ( [0-9]+ ('.' [0-9]*)? | '.' [0-9]+ ) ( [eE] [+-]? [0-9]+ )?
	begin := d.pos
	if c := d.peek(0); c == '+' || c == '-' {
		d.pos++
	}
	intDigits := d.skipDigits()
	fracDigits := 0
	if d.peek(0) == '.' {
		d.pos++
		fracDigits = d.skipDigits()
	}
	if intDigits == 0 && fracDigits == 0 {
		return 0, d.fail(start, "bad float")
	}
	if c := d.peek(0); c == 'e' || c == 'E' {
		d.pos++
		if c := d.peek(0); c == '+' || c == '-' {
			d.pos++
		}
		if d.skipDigits() == 0 {
			return 0, d.fail(start, "bad float exponent")
		}
	}
	text := string(d.data[begin:d.pos])
	if err := d.expect(";", start); err != nil {
		return 0, err
	}
	f, err := strconv.ParseFloat(text, 64)
	if err != nil && !errors.Is(err, strconv.ErrRange) {
		return 0, d.fail(start, "bad float")
	}
	return f, nil
}

func (d *decoder) skipDigits() int {
	begin := d.pos
	for d.pos < len(d.data) && isDigit(d.data[d.pos]) {
		d.pos++
	}
	return d.pos - begin
}

// str parses s:N:"...";  or S:N:"...";  (S: has \xx hex escapes, N counts
// decoded bytes).
func (d *decoder) str(start int) (string, error) {
	escaped := d.data[d.pos] == 'S'
	if escaped {
		d.warn(DeprecatedSFormat, start)
	}
	d.pos += 2
	n, err := d.uiv(start)
	if err != nil {
		return "", err
	}
	if err := d.expect(":\"", start); err != nil {
		return "", err
	}
	var s string
	if !escaped {
		if n > uint64(len(d.data)-d.pos) {
			return "", d.fail(start, "string length past end of data")
		}
		s = string(d.data[d.pos : d.pos+int(n)])
		d.pos += int(n)
	} else {
		if n > uint64(len(d.data)-d.pos) {
			return "", d.fail(start, "string length past end of data")
		}
		buf := make([]byte, 0, n)
		for range n {
			if d.pos >= len(d.data) {
				return "", d.fail(start, "string length past end of data")
			}
			c := d.data[d.pos]
			if c != '\\' {
				buf = append(buf, c)
				d.pos++
				continue
			}
			var ch byte
			for range 2 {
				d.pos++
				h, ok := hexVal(d.peek(0))
				if d.pos >= len(d.data) || !ok {
					return "", d.fail(start, "bad escape in S: string")
				}
				ch = ch<<4 | h
			}
			buf = append(buf, ch)
			d.pos++
		}
		s = string(buf)
	}
	if err := d.expect("\";", start); err != nil {
		return "", err
	}
	return s, nil
}

func hexVal(c byte) (byte, bool) {
	switch {
	case c >= '0' && c <= '9':
		return c - '0', true
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10, true
	case c >= 'A' && c <= 'F':
		return c - 'A' + 10, true
	}
	return 0, false
}

// arrayKey parses an i:, s: or S: key.
func (d *decoder) arrayKey() (Key, error) {
	start := d.pos
	if d.pos+1 >= len(d.data) || d.data[d.pos+1] != ':' {
		return Key{}, d.fail(start, "bad key")
	}
	switch d.data[d.pos] {
	case 'i':
		d.pos += 2
		n, of, err := d.iv(start, true)
		if err != nil {
			return Key{}, err
		}
		if err := d.expect(";", start); err != nil {
			return Key{}, err
		}
		if of {
			d.warn(WarnIntRange, start)
		}
		return IntKey(n), nil
	case 's', 'S':
		s, err := d.str(start)
		if err != nil {
			return Key{}, err
		}
		return StrKey(s), nil
	}
	return Key{}, d.fail(start, "key must be int or string")
}

func (d *decoder) array(loc *location, start int) error {
	d.pos += 2
	// The count is unsigned, but PHP parses it with parse_iv: leading
	// zeros are free and a value past int64 is an error.
	if !isDigit(d.peek(0)) {
		return d.fail(start, "expected digits")
	}
	n, of, err := d.iv(start, true)
	if err != nil {
		return err
	}
	if of {
		d.warn(WarnIntRange, start)
		return d.fail(start, "array size out of range")
	}
	if err := d.expect(":{", start); err != nil {
		return err
	}
	// Each entry takes at least 6 bytes ("i:0;N;"): a larger count cannot fit.
	if n > int64(len(d.data)-d.pos) {
		return d.fail(start, "array size past end of data")
	}
	a := &Array{index: make(map[Key]int, min(n, 1024))}
	loc.set(a)
	if n > 0 {
		d.depth++
		if d.depth > MaxDepth {
			return d.fail(start, "maximum depth exceeded")
		}
		d.inProgress[a] = true
		for range n {
			k, err := d.arrayKey()
			if err != nil {
				return err
			}
			if err := d.value(&location{arr: a, key: k}); err != nil {
				return err
			}
		}
		delete(d.inProgress, a)
		d.depth--
	}
	return d.expect("}", start)
}

// className parses N:"name" for O: and C:.
func (d *decoder) className(start int) (string, error) {
	n, err := d.uiv(start)
	if err != nil {
		return "", err
	}
	if err := d.expect(":\"", start); err != nil {
		return "", err
	}
	if n == 0 || n > uint64(len(d.data)-d.pos) {
		return "", d.fail(start, "bad class name length")
	}
	name := d.data[d.pos : d.pos+int(n)]
	for i, c := range name {
		if !classChar(c) || (i == 0 && c == '\\') {
			return "", d.fail(start, "bad class name")
		}
	}
	d.pos += int(n)
	if err := d.expect("\":", start); err != nil {
		return "", err
	}
	return string(name), nil
}

func classChar(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' ||
		c == '_' || c == '\\' || c >= 0x80
}

func (d *decoder) object(loc *location, start int, custom bool) error {
	d.pos += 2
	name, err := d.className(start)
	if err != nil {
		return err
	}
	// The count is parse_iv2: an optional sign and optional digits.
	n, of, err := d.iv(start, false)
	if err != nil {
		return err
	}
	if of {
		d.warn(WarnIntRange, start)
		return d.fail(start, "count out of range")
	}
	if n < 0 {
		return d.fail(start, "negative count")
	}
	if err := d.expect(":{", start); err != nil {
		return err
	}
	o := &Object{Class: name}
	if custom {
		// C: carries n bytes of payload for a Serializable class. With no
		// class loaded PHP drops it and gives an object with no properties.
		if n > int64(len(d.data)-d.pos) {
			return d.fail(start, "payload past end of data")
		}
		d.pos += int(n)
		if err := d.expect("}", start); err != nil {
			return err
		}
		d.warn(WarnNoUnserializer, start)
		loc.set(o)
		return nil
	}
	if n > int64(len(d.data)-d.pos) {
		return d.fail(start, "property count past end of data")
	}
	// PHP stores the class name in a hidden first property.
	o.Props = append(make([]Prop, 0, min(n+1, 64)), Prop{Name: magicProp, Value: String(name)})
	st := &objState{obj: o, index: map[string]int{magicProp: 0}}
	d.objects = append(d.objects, st)
	loc.set(o)
	d.depth++
	if d.depth > MaxDepth {
		return d.fail(start, "maximum depth exceeded")
	}
	for range n {
		k, err := d.arrayKey()
		if err != nil {
			return err
		}
		if err := d.value(&location{obj: st, prop: k.String()}); err != nil {
			return err
		}
	}
	d.depth--
	return d.expect("}", start)
}

// finishObjects sets each class name from the hidden property and drops it.
func (d *decoder) finishObjects() {
	for _, st := range d.objects {
		o := st.obj
		o.Class = IncompleteClass
		if s, ok := o.Props[0].Value.(String); ok && !st.refMagic {
			o.Class = string(s)
		}
		o.Props = o.Props[1:]
	}
}
