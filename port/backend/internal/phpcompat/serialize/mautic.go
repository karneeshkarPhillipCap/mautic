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
//   - It returns an error when unserialize() fails, except for the valid
//     input "b:0;", which gives Bool(false).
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
	return v, nil
}
