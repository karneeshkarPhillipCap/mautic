// Package doctrinearray is Mautic\CoreBundle\Doctrine\Type\ArrayType, the
// Doctrine 'array' column type: a PHP serialize() string in a CLOB column.
// Columns (columns_gen.go) lists the columns that use it.
package doctrinearray

import (
	"bytes"
	"errors"

	"mauticgo/internal/phpcompat/serialize"
)

// Column is one database column that has the Doctrine 'array' type.
type Column struct {
	Table    string // table name without the Mautic table prefix
	Column   string
	Entity   string // PHP class of the entity
	Field    string // PHP property of the entity
	Nullable bool
}

// ErrNullByte is returned by ToDatabase when the serialized array contains a
// NUL byte. PHP throws ConversionException, because a text column cannot
// keep the value. PHP writes a NUL in the name of a private or protected
// property, so the error also comes from a NUL in a string or key.
var ErrNullByte = errors.New("doctrinearray: serialized array includes a null byte")

// ToDatabase is ArrayType::convertToDatabaseValue:
//
//   - a nil Value or serialize.Null gives "N;",
//   - any other value that is not an *serialize.Array gives "a:0:{}",
//   - an *serialize.Array gives serialize.Marshal of it, or ErrNullByte.
//
// It also returns the serialize.Marshal error for a nil *serialize.Array or
// an array that contains itself.
func ToDatabase(v serialize.Value) ([]byte, error) {
	switch x := v.(type) {
	case nil, serialize.Null:
		return []byte("N;"), nil
	case *serialize.Array:
		out, err := serialize.Marshal(x)
		if err != nil {
			return nil, err
		}
		if bytes.IndexByte(out, 0) >= 0 {
			return nil, ErrNullByte
		}
		return out, nil
	}
	return []byte("a:0:{}"), nil
}

// ToPHP is ArrayType::convertToPHPValue. Set valid to false for SQL NULL,
// which gives serialize.Null. Otherwise data is the column value, and:
//
//   - data that unserialize() reads with no warning gives its value. This
//     is not always an array: "i:5;" gives Int(5), "N;" gives Null, and
//     "b:0;" gives Bool(false).
//   - empty data gives Bool(false), because PHP's unserialize() returns
//     false for an empty string and does not warn.
//   - data that unserialize() cannot read, or reads with a warning, gives an
//     empty *serialize.Array. PHP turns the warning into ConversionException
//     and catches it. So trailing bytes, an int out of range, a C: object
//     and nesting deeper than serialize.MaxDepth all give an empty array.
//
// Objects come back as *serialize.Object, as serialize.Decode gives them.
//
// Differences from PHP, which has the entity classes loaded:
//
//   - PHP removes a top-level array element that is an object of a loaded
//     class that declares a private or protected property. It does not
//     remove an object of an unknown class (__PHP_Incomplete_Class), even
//     with mangled "\0*\0name" properties, because ReflectionObject sees no
//     declared properties on it. ToPHP has no classes, so it removes nothing.
//   - PHP calls __unserialize/__wakeup of a loaded class, which can change
//     the object or throw. ToPHP does not.
//
// The error is serialize.ErrCycle for data whose R: reference makes an array
// contain itself, which PHP accepts. Otherwise it is nil.
func ToPHP(data []byte, valid bool) (serialize.Value, error) {
	if !valid {
		return serialize.Null{}, nil
	}
	if len(data) == 0 {
		return serialize.Bool(false), nil
	}
	v, warnings, err := serialize.Decode(data)
	if errors.Is(err, serialize.ErrCycle) {
		return nil, err
	}
	if err != nil {
		return serialize.NewArray(), nil
	}
	// ArrayType turns each warning into an empty array, but lets
	// deprecations through to the normal handler.
	for _, w := range warnings {
		if !w.IsDeprecation() {
			return serialize.NewArray(), nil
		}
	}
	return v, nil
}
