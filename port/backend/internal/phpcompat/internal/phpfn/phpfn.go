// Package phpfn has byte-exact copies of the PHP 8.4 string functions that
// the phpcompat packages need.
package phpfn

const upperHex = "0123456789ABCDEF"

// URLEncode is PHP urlencode(): bytes other than [A-Za-z0-9_.-] become %XX
// (uppercase), and a space becomes '+'. '~' is encoded as %7E.
func URLEncode(s []byte) string {
	out := make([]byte, 0, len(s)*3)
	for _, c := range s {
		switch {
		case c == ' ':
			out = append(out, '+')
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '-', c == '_', c == '.':
			out = append(out, c)
		default:
			out = append(out, '%', upperHex[c>>4], upperHex[c&15])
		}
	}
	return string(out)
}

// URLDecode is PHP urldecode(): '+' becomes a space and %XX becomes a byte.
// A '%' that is not followed by two hex digits stays as is.
func URLDecode(s string) []byte {
	out := make([]byte, 0, len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '+':
			out = append(out, ' ')
		case c == '%' && i+2 < len(s) && isHex(s[i+1]) && isHex(s[i+2]):
			out = append(out, hexVal(s[i+1])<<4|hexVal(s[i+2]))
			i += 2
		default:
			out = append(out, c)
		}
	}
	return out
}

func isHex(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F'
}

func hexVal(c byte) byte {
	switch {
	case c >= 'a':
		return c - 'a' + 10
	case c >= 'A':
		return c - 'A' + 10
	}
	return c - '0'
}

// Base64Decode is PHP base64_decode($s) in its default non-strict mode
// (php_base64_decode_ex): it skips every byte outside A-Z a-z 0-9 + /,
// including '=', and drops the bits of a last incomplete byte.
// It never fails. OpenSSL's openssl_decrypt() with options=0 decodes its
// input the same way.
func Base64Decode(s []byte) []byte {
	out := make([]byte, 0, len(s)*3/4+1)
	var acc uint32
	n := 0
	for _, c := range s {
		v, ok := b64val(c)
		if !ok {
			continue
		}
		acc = acc<<6 | uint32(v)
		n++
		if n == 4 {
			out = append(out, byte(acc>>16), byte(acc>>8), byte(acc))
			acc, n = 0, 0
		}
	}
	switch n {
	case 2:
		out = append(out, byte(acc>>4))
	case 3:
		out = append(out, byte(acc>>10), byte(acc>>2))
	}
	return out
}

func b64val(c byte) (byte, bool) {
	switch {
	case c >= 'A' && c <= 'Z':
		return c - 'A', true
	case c >= 'a' && c <= 'z':
		return c - 'a' + 26, true
	case c >= '0' && c <= '9':
		return c - '0' + 52, true
	case c == '+':
		return 62, true
	case c == '/':
		return 63, true
	}
	return 0, false
}

// Trim is PHP trim($s) with the default characters " \t\n\r\0\x0B".
func Trim(s []byte) []byte {
	isSpace := func(c byte) bool {
		return c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == 0 || c == 0x0B
	}
	for len(s) > 0 && isSpace(s[0]) {
		s = s[1:]
	}
	for len(s) > 0 && isSpace(s[len(s)-1]) {
		s = s[:len(s)-1]
	}
	return s
}

// PackHex is PHP pack('H*', $s): two hex digits per byte, high nibble
// first. An odd last digit fills the high nibble and the low nibble is 0.
// PHP warns about a byte that is not a hex digit and uses 0 for that nibble;
// PackHex does the same and reports ok=false.
func PackHex(s string) (out []byte, ok bool) {
	ok = true
	out = make([]byte, (len(s)+1)/2)
	for i := range len(s) {
		c := s[i]
		var v byte
		if isHex(c) {
			v = hexVal(c)
		} else {
			ok = false
		}
		if i%2 == 0 {
			out[i/2] = v << 4
		} else {
			out[i/2] |= v
		}
	}
	return out, ok
}
