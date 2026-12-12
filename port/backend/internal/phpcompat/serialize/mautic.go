package serialize

import (
	"errors"
	"fmt"
	"regexp"
)

// ErrContainsObject is returned by SerializerDecode for input that the
// Mautic object check matches. PHP throws InvalidArgumentException.
var ErrContainsObject = errors.New("serialize: the string contains an object")

// mauticObjectRe is the check in Mautic\CoreBundle\Helper\Serializer::decode.
// It scans the raw bytes, so it also matches text inside a string value,
// and it does not match C: objects.
var mauticObjectRe = regexp.MustCompile(`(^|;|\{|\})O:\+?[0-9]+:"`)

// SerializerDecode is Mautic\CoreBundle\Helper\Serializer::decode($s) with
// its default options (allowed_classes=false):
//
//   - It returns ErrContainsObject when the bytes match (^|;|{|})O:\+?[0-9]+:"
//     anywhere, also inside a string value such as s:5:"x;O:1:".
//   - It returns an error when unserialize() fails, and also when the
//     result is false and the input is not exactly "b:0;" (so "b:0;x"
//     is an error, as PHP sees false and cannot tell it from a failure).
//   - It ignores warnings, because PHP calls @unserialize(). So trailing
//     bytes are accepted, and a C: object gives an *Object with no
//     properties.
//
// It also returns ErrCycle for a recursive array, which PHP accepts.
func SerializerDecode(data []byte) (Value, error) {
	if mauticObjectRe.Match(data) {
		return nil, ErrContainsObject
	}
	v, _, err := Decode(data)
	if err != nil {
		return nil, fmt.Errorf("serialize: the serialized string is invalid: %w", err)
	}
	if v == Bool(false) && string(data) != "b:0;" {
		return nil, errors.New("serialize: the serialized string is invalid: false with trailing data")
	}
	return v, nil
}
