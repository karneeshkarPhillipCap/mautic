// Package clickthrough is Mautic\CoreBundle\Helper\ClickthroughHelper:
// the "ct" (and tracking pixel "d") query value that carries a PHP array as
// urlencode(base64_encode(serialize($array))).
package clickthrough

import (
	"encoding/base64"
	"errors"
	"fmt"

	"mauticgo/internal/phpcompat/internal/phpfn"
	"mauticgo/internal/phpcompat/serialize"
)

// ErrInvalid is PHP InvalidDecodedStringException ("The string ... is not a
// serialized array"). Every error from Decode wraps it.
var ErrInvalid = errors.New("clickthrough: not a serialized array")

// Encode is ClickthroughHelper::encodeArrayForUrl($array).
func Encode(a *serialize.Array) (string, error) {
	if a == nil {
		a = serialize.NewArray()
	}
	ser, err := serialize.Marshal(a)
	if err != nil {
		return "", err
	}
	return phpfn.URLEncode([]byte(base64.StdEncoding.EncodeToString(ser))), nil
}

// Decode is ClickthroughHelper::decodeArrayFromUrl($s, $urlDecode).
//
//   - urlDecode=true runs PHP urldecode() first. Most PHP callers pass a
//     value that Symfony has already URL-decoded, so this is a second decode.
//     Pass what the PHP caller passes to get the same result.
//   - base64_decode() is the lenient PHP one: bytes outside the alphabet are
//     skipped.
//   - An empty result, or the result "0", gives an empty array and no error
//     (PHP empty()).
//   - A result whose first byte is not 'a' or 'A' gives ErrInvalid.
//   - The rest is serialize.SerializerDecode, which must give an array.
//     Trailing bytes after the array are accepted, as in PHP.
func Decode(s string, urlDecode bool) (*serialize.Array, error) {
	raw := []byte(s)
	if urlDecode {
		raw = phpfn.URLDecode(s)
	}
	decoded := phpfn.Base64Decode(raw)
	if len(decoded) == 0 || string(decoded) == "0" {
		return serialize.NewArray(), nil
	}
	if decoded[0] != 'a' && decoded[0] != 'A' {
		return nil, fmt.Errorf("%w: %q", ErrInvalid, decoded)
	}
	v, err := serialize.SerializerDecode(decoded)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	a, ok := v.(*serialize.Array)
	if !ok {
		return nil, fmt.Errorf("%w: %q", ErrInvalid, decoded)
	}
	return a, nil
}
