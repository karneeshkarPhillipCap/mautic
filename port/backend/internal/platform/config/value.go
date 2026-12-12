package config

import (
	"fmt"
	"math"
	"strconv"
)

// Value is a PHP value read from a config file. It is one of:
// nil, bool, int64, float64, string, *Array.
type Value = any

// Key is a PHP array key. PHP keys are ints or strings, never both:
// the string "8" becomes the int 8 (see NormalizeKey).
type Key struct {
	Str   string
	Int   int64
	IsInt bool
}

// StrKey returns the key for s, with the PHP rule for decimal strings.
func StrKey(s string) Key { return NormalizeKey(s) }

// IntKey returns an int key.
func IntKey(i int64) Key { return Key{Int: i, IsInt: true} }

func (k Key) String() string {
	if k.IsInt {
		return strconv.FormatInt(k.Int, 10)
	}
	return k.Str
}

// NormalizeKey applies the PHP array key cast to a string key.
// A string that is a canonical decimal int ("0", "12", "-3", not "012" or "-0") becomes an int key.
func NormalizeKey(s string) Key {
	if isCanonicalInt(s) {
		if i, err := strconv.ParseInt(s, 10, 64); err == nil {
			return IntKey(i)
		}
	}
	return Key{Str: s}
}

func isCanonicalInt(s string) bool {
	if s == "" {
		return false
	}
	d := s
	if d[0] == '-' {
		d = d[1:]
		if d == "0" {
			return false
		}
	}
	if d == "" || (len(d) > 1 && d[0] == '0') {
		return false
	}
	for i := 0; i < len(d); i++ {
		if d[i] < '0' || d[i] > '9' {
			return false
		}
	}
	return true
}

// Array is an ordered PHP array.
type Array struct {
	keys    []Key
	vals    []Value
	index   map[Key]int
	nextInt int64
	hasInt  bool
}

// NewArray returns an empty array.
func NewArray() *Array { return &Array{index: map[Key]int{}} }

// Len gives the number of entries.
func (a *Array) Len() int {
	if a == nil {
		return 0
	}
	return len(a.keys)
}

// Set sets key k to v. A new key goes to the end, as in PHP.
func (a *Array) Set(k Key, v Value) {
	if i, ok := a.index[k]; ok {
		a.vals[i] = v
		return
	}
	a.index[k] = len(a.keys)
	a.keys = append(a.keys, k)
	a.vals = append(a.vals, v)
	// PHP 8.3+: the next free int key is one more than the largest int key,
	// also when that key is negative.
	if k.IsInt && (!a.hasInt || k.Int >= a.nextInt) {
		a.hasInt = true
		if k.Int == math.MaxInt64 {
			a.nextInt = k.Int
		} else {
			a.nextInt = k.Int + 1
		}
	}
}

// SetStr sets a string key (with the PHP decimal string rule).
func (a *Array) SetStr(k string, v Value) { a.Set(NormalizeKey(k), v) }

// Append adds v with the next int key, like $a[] = v.
func (a *Array) Append(v Value) { a.Set(IntKey(a.nextInt), v) }

// Get returns the value for k.
func (a *Array) Get(k Key) (Value, bool) {
	if a == nil {
		return nil, false
	}
	i, ok := a.index[k]
	if !ok {
		return nil, false
	}
	return a.vals[i], true
}

// GetStr returns the value for the string key k.
func (a *Array) GetStr(k string) (Value, bool) { return a.Get(NormalizeKey(k)) }

// Has reports if the key exists (array_key_exists, so a null value counts).
func (a *Array) Has(k string) bool { _, ok := a.GetStr(k); return ok }

// Keys returns the keys in order.
func (a *Array) Keys() []Key {
	if a == nil {
		return nil
	}
	return append([]Key(nil), a.keys...)
}

// Each calls fn for each entry in order.
func (a *Array) Each(fn func(k Key, v Value)) {
	if a == nil {
		return
	}
	for i, k := range a.keys {
		fn(k, a.vals[i])
	}
}

// Delete removes key k (unset). It keeps the next int key, as PHP does.
func (a *Array) Delete(k Key) {
	i, ok := a.index[k]
	if !ok {
		return
	}
	a.keys = append(a.keys[:i], a.keys[i+1:]...)
	a.vals = append(a.vals[:i], a.vals[i+1:]...)
	delete(a.index, k)
	for j := i; j < len(a.keys); j++ {
		a.index[a.keys[j]] = j
	}
}

// IsList reports if the keys are 0..n-1 in order (PHP array_is_list).
// json_encode writes such an array as a JSON array.
func (a *Array) IsList() bool {
	for i, k := range a.keys {
		if !k.IsInt || k.Int != int64(i) {
			return false
		}
	}
	return true
}

// Clone returns a deep copy.
func (a *Array) Clone() *Array {
	if a == nil {
		return nil
	}
	out := &Array{
		keys:    append([]Key(nil), a.keys...),
		vals:    make([]Value, len(a.vals)),
		index:   make(map[Key]int, len(a.index)),
		nextInt: a.nextInt,
		hasInt:  a.hasInt,
	}
	for k, i := range a.index {
		out.index[k] = i
	}
	for i, v := range a.vals {
		if sub, ok := v.(*Array); ok {
			out.vals[i] = sub.Clone()
		} else {
			out.vals[i] = v
		}
	}
	return out
}

// Merge returns array_merge(a, b...): string keys of later arrays replace
// earlier ones, and int keys are renumbered and appended.
func Merge(arrays ...*Array) *Array {
	out := NewArray()
	for _, a := range arrays {
		a.Each(func(k Key, v Value) {
			if k.IsInt {
				out.Append(v)
			} else {
				out.Set(k, v)
			}
		})
	}
	return out
}

// ToAny converts a PHP value to plain Go values: a list becomes []any and
// any other array becomes map[string]any. Scalars stay the same.
func ToAny(v Value) any {
	a, ok := v.(*Array)
	if !ok {
		return v
	}
	if a.IsList() {
		out := make([]any, len(a.vals))
		for i, x := range a.vals {
			out[i] = ToAny(x)
		}
		return out
	}
	out := make(map[string]any, len(a.vals))
	a.Each(func(k Key, x Value) { out[k.String()] = ToAny(x) })
	return out
}

// Truthy is the PHP cast to bool.
func Truthy(v Value) bool {
	switch x := v.(type) {
	case nil:
		return false
	case bool:
		return x
	case int64:
		return x != 0
	case float64:
		return x != 0
	case string:
		return x != "" && x != "0"
	case *Array:
		return x.Len() > 0
	default:
		return true
	}
}

// ToPHPString is the PHP cast to string for scalars.
// It returns an error for arrays, as PHP does ("Array to string conversion"
// is only a warning in PHP, but no Mautic code wants that result).
func ToPHPString(v Value) (string, error) {
	switch x := v.(type) {
	case nil:
		return "", nil
	case bool:
		if x {
			return "1", nil
		}
		return "", nil
	case int64:
		return strconv.FormatInt(x, 10), nil
	case float64:
		return FormatPHPFloat(x), nil
	case string:
		return x, nil
	default:
		return "", fmt.Errorf("cannot convert %s to string", TypeName(v))
	}
}

// FormatPHPFloat formats f as a PHP string cast does, with the default
// ini precision=14: 0.1+0.2 gives "0.3", 1e15 gives "1.0E+15".
func FormatPHPFloat(f float64) string { return phpGcvt(f, 14, 'E') }

// TypeName gives the PHP type name, for errors.
func TypeName(v Value) string {
	switch v.(type) {
	case nil:
		return "null"
	case bool:
		return "bool"
	case int64:
		return "int"
	case float64:
		return "float"
	case string:
		return "string"
	case *Array:
		return "array"
	case enumCase:
		return "enum case"
	default:
		return fmt.Sprintf("%T", v)
	}
}

// Equal reports if two PHP values are identical (===), with arrays compared by order, keys and values.
func Equal(a, b Value) bool {
	switch x := a.(type) {
	case *Array:
		y, ok := b.(*Array)
		if !ok || x.Len() != y.Len() {
			return false
		}
		for i, k := range x.keys {
			if y.keys[i] != k || !Equal(x.vals[i], y.vals[i]) {
				return false
			}
		}
		return true
	default:
		return a == b
	}
}
