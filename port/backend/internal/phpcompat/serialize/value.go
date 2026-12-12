// Package serialize reads and writes the PHP serialize() format byte for byte
// as PHP 8.4 does, so Go and PHP can share the same database rows.
//
// Marshal matches serialize() with serialize_precision=-1.
// Unmarshal matches unserialize($s, ['allowed_classes' => false]):
// every object becomes an incomplete object that keeps its class name and
// properties, and no PHP code runs.
package serialize

import (
	"iter"
	"strconv"
)

// Value is one decoded PHP value.
// The concrete types are Null, Bool, Int, Float, String, *Array and *Object.
type Value interface {
	phpValue()
}

// Null is PHP null.
type Null struct{}

// Bool is a PHP bool.
type Bool bool

// Int is a PHP int (64-bit).
type Int int64

// Float is a PHP float.
type Float float64

// String is a PHP string. It is a byte string and can hold any bytes.
type String string

func (Null) phpValue()    {}
func (Bool) phpValue()    {}
func (Int) phpValue()     {}
func (Float) phpValue()   {}
func (String) phpValue()  {}
func (*Array) phpValue()  {}
func (*Object) phpValue() {}

// Key is a PHP array key: an int or a string.
// A string that PHP treats as an int ("5", "-5", but not "05" or "-0")
// is always stored as an int key, as PHP does.
type Key struct {
	str   string
	num   int64
	isStr bool
}

// IntKey returns an int key.
func IntKey(n int64) Key { return Key{num: n} }

// StrKey returns the key PHP uses for the string s.
// A canonical decimal int string in the int64 range becomes an int key.
func StrKey(s string) Key {
	if n, ok := numericKey(s); ok {
		return Key{num: n}
	}
	return Key{str: s, isStr: true}
}

// IsInt reports whether k is an int key.
func (k Key) IsInt() bool { return !k.isStr }

// Int returns the int value of an int key, and 0 for a string key.
func (k Key) Int() int64 { return k.num }

// String returns the key as PHP would cast it to string.
func (k Key) String() string {
	if k.isStr {
		return k.str
	}
	return strconv.FormatInt(k.num, 10)
}

// numericKey is ZEND_HANDLE_NUMERIC_STR: "0" or -?[1-9][0-9]* in the int64 range.
func numericKey(s string) (int64, bool) {
	if s == "" || len(s) > 20 {
		return 0, false
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || strconv.FormatInt(n, 10) != s {
		return 0, false
	}
	return n, true
}

// Array is a PHP array: an ordered map from Key to Value.
// The zero value is an empty array.
type Array struct {
	keys  []Key
	vals  []Value
	index map[Key]int
	// next is nNextFreeElement: the key that Append uses.
	// hasNext is false until the first int key, which makes Append use 0.
	next    int64
	hasNext bool
	// ref is true when Decode saw an R: reference to this array. Marshal
	// then writes later occurrences as "R:N;", as PHP writes a reference.
	ref bool
}

// NewArray returns an empty array.
func NewArray() *Array {
	return &Array{index: map[Key]int{}}
}

// List returns a PHP list: the values with keys 0, 1, 2, and so on.
func List(vals ...Value) *Array {
	a := &Array{index: make(map[Key]int, len(vals))}
	for _, v := range vals {
		_ = a.Append(v) // cannot fail: keys count up from 0
	}
	return a
}

// Len returns the number of entries.
func (a *Array) Len() int { return len(a.keys) }

// Get returns the value for k.
func (a *Array) Get(k Key) (Value, bool) {
	i, ok := a.index[k]
	if !ok {
		return nil, false
	}
	return a.vals[i], true
}

// Set sets the value for k. A new key goes to the end.
// An existing key keeps its position, as in PHP.
func (a *Array) Set(k Key, v Value) {
	if a.index == nil {
		a.index = map[Key]int{}
	}
	if i, ok := a.index[k]; ok {
		a.vals[i] = v
		return
	}
	a.index[k] = len(a.keys)
	a.keys = append(a.keys, k)
	a.vals = append(a.vals, v)
	if !k.isStr && (!a.hasNext || k.num >= a.next) {
		a.hasNext = true
		if k.num < 1<<63-1 {
			a.next = k.num + 1
		} else {
			a.next = k.num
		}
	}
}

// ErrNextIndexOccupied is returned by Append when the next int key is in use.
// PHP throws "Cannot add element to the array as the next element is already occupied".
var ErrNextIndexOccupied = errorString("serialize: cannot append, the next array index is already occupied")

// Append adds v with the next int key, as PHP $a[] = v does.
// After a negative int key -n, the next key is -n+1, as in PHP 8.3 and later.
func (a *Array) Append(v Value) error {
	k := IntKey(0)
	if a.hasNext {
		k = IntKey(a.next)
	}
	if _, ok := a.index[k]; ok {
		return ErrNextIndexOccupied
	}
	a.Set(k, v)
	return nil
}

// Delete removes k. Like PHP unset(), it does not change the next append key.
func (a *Array) Delete(k Key) {
	i, ok := a.index[k]
	if !ok {
		return
	}
	delete(a.index, k)
	a.keys = append(a.keys[:i], a.keys[i+1:]...)
	a.vals = append(a.vals[:i], a.vals[i+1:]...)
	for j := i; j < len(a.keys); j++ {
		a.index[a.keys[j]] = j
	}
}

// At returns the key and value at position i (0 <= i < Len).
func (a *Array) At(i int) (Key, Value) { return a.keys[i], a.vals[i] }

// All returns the entries in order.
func (a *Array) All() iter.Seq2[Key, Value] {
	return func(yield func(Key, Value) bool) {
		for i, k := range a.keys {
			if !yield(k, a.vals[i]) {
				return
			}
		}
	}
}

// IncompleteClass is the class name PHP gives an incomplete object
// whose __PHP_Incomplete_Class_Name property is not a string.
const IncompleteClass = "__PHP_Incomplete_Class"

// Object is a PHP object as unserialize() gives it with allowed_classes=false.
// Props keep their serialized names: a protected property is "\x00*\x00name"
// and a private property is "\x00Class\x00name".
type Object struct {
	Class string
	Props []Prop
}

// Prop is one object property.
type Prop struct {
	Name  string
	Value Value
}

// Get returns the property with the given name.
func (o *Object) Get(name string) (Value, bool) {
	for _, p := range o.Props {
		if p.Name == name {
			return p.Value, true
		}
	}
	return nil, false
}

// Set sets a property. A new name goes to the end.
func (o *Object) Set(name string, v Value) {
	for i := range o.Props {
		if o.Props[i].Name == name {
			o.Props[i].Value = v
			return
		}
	}
	o.Props = append(o.Props, Prop{Name: name, Value: v})
}

type errorString string

func (e errorString) Error() string { return string(e) }
