// Package phptest reads the JSON fixtures that testdata/gen.php writes from
// real PHP output. It is for tests only.
package phptest

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"testing"

	"mauticgo/internal/phpcompat/serialize"
)

// Desc is a PHP value tree as gen.php writes it (see the gen.php header).
type Desc struct {
	T  string               `json:"t"`
	V  json.RawMessage      `json:"v"`
	E  [][2]json.RawMessage `json:"e"`
	ID int                  `json:"id"`
	C  string               `json:"c"`
	P  [][2]json.RawMessage `json:"p"`
}

// Load reads testdata/<name> into v.
func Load(t testing.TB, name string, v any) {
	t.Helper()
	_, file, _, _ := runtime.Caller(0)
	path := filepath.Join(filepath.Dir(file), "..", "..", "testdata", name)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read fixture (run: cd internal/phpcompat/testdata && php gen.php): %v", err)
	}
	if err := json.Unmarshal(raw, v); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
}

// B64 decodes standard base64 or fails the test.
func B64(t testing.TB, s string) []byte {
	t.Helper()
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		t.Fatalf("bad base64 in fixture: %v", err)
	}
	return b
}

// FloatBits turns gen.php's fbits() (pack('E'), big-endian hex) into a float.
func FloatBits(t testing.TB, h string) float64 {
	t.Helper()
	u, err := strconv.ParseUint(h, 16, 64)
	if err != nil || len(h) != 16 {
		t.Fatalf("bad float bits %q", h)
	}
	return math.Float64frombits(u)
}

// Build turns d into a Value. Objects with the same id are one pointer.
func Build(t testing.TB, d Desc) serialize.Value {
	t.Helper()
	return build(t, d, map[int]*serialize.Object{})
}

func build(t testing.TB, d Desc, objs map[int]*serialize.Object) serialize.Value {
	t.Helper()
	str := func(m json.RawMessage) string {
		var s string
		if err := json.Unmarshal(m, &s); err != nil {
			t.Fatalf("bad fixture: %v", err)
		}
		return s
	}
	sub := func(m json.RawMessage) Desc {
		var v Desc
		if err := json.Unmarshal(m, &v); err != nil {
			t.Fatalf("bad fixture: %v", err)
		}
		return v
	}
	switch d.T {
	case "N":
		return serialize.Null{}
	case "b":
		return serialize.Bool(string(d.V) == "true")
	case "i":
		n, err := strconv.ParseInt(str(d.V), 10, 64)
		if err != nil {
			t.Fatalf("bad fixture int: %v", err)
		}
		return serialize.Int(n)
	case "d":
		return serialize.Float(FloatBits(t, str(d.V)))
	case "s":
		return serialize.String(B64(t, str(d.V)))
	case "a":
		a := serialize.NewArray()
		for _, e := range d.E {
			var k struct {
				I *string `json:"i"`
				S *string `json:"s"`
			}
			if err := json.Unmarshal(e[0], &k); err != nil {
				t.Fatalf("bad fixture: %v", err)
			}
			var key serialize.Key
			if k.I != nil {
				n, err := strconv.ParseInt(*k.I, 10, 64)
				if err != nil {
					t.Fatalf("bad fixture key: %v", err)
				}
				key = serialize.IntKey(n)
			} else {
				// PHP never keeps a canonical int string as a string key,
				// so StrKey gives the same key.
				key = serialize.StrKey(string(B64(t, *k.S)))
				if key.IsInt() {
					t.Fatalf("fixture has string key %q that PHP stores as int", key)
				}
			}
			a.Set(key, build(t, sub(e[1]), objs))
		}
		return a
	case "O":
		o := &serialize.Object{Class: string(B64(t, d.C))}
		objs[d.ID] = o
		for _, p := range d.P {
			o.Props = append(o.Props, serialize.Prop{Name: string(B64(t, str(p[0]))), Value: build(t, sub(p[1]), objs)})
		}
		return o
	case "r":
		o, ok := objs[d.ID]
		if !ok {
			t.Fatalf("fixture refers to unknown object %d", d.ID)
		}
		return o
	}
	t.Fatalf("bad fixture type %q", d.T)
	return nil
}

// Equal compares two values by content. Floats compare by bits (all NaNs
// are equal). Objects must pair up one to one, so shared objects stay shared.
func Equal(a, b serialize.Value) error {
	return equal(a, b, map[*serialize.Object]*serialize.Object{})
}

func equal(a, b serialize.Value, pairs map[*serialize.Object]*serialize.Object) error {
	switch x := a.(type) {
	case serialize.Float:
		y, ok := b.(serialize.Float)
		if !ok {
			return fmt.Errorf("got %T, want Float", b)
		}
		if math.IsNaN(float64(x)) && math.IsNaN(float64(y)) {
			return nil
		}
		if math.Float64bits(float64(x)) != math.Float64bits(float64(y)) {
			return fmt.Errorf("float %v != %v", x, y)
		}
		return nil
	case *serialize.Array:
		y, ok := b.(*serialize.Array)
		if !ok {
			return fmt.Errorf("got %T, want *Array", b)
		}
		if x.Len() != y.Len() {
			return fmt.Errorf("array len %d != %d", x.Len(), y.Len())
		}
		for i := range x.Len() {
			kx, vx := x.At(i)
			ky, vy := y.At(i)
			if kx != ky {
				return fmt.Errorf("key %d: %q != %q", i, kx, ky)
			}
			if err := equal(vx, vy, pairs); err != nil {
				return fmt.Errorf("[%s]: %w", kx, err)
			}
		}
		return nil
	case *serialize.Object:
		y, ok := b.(*serialize.Object)
		if !ok {
			return fmt.Errorf("got %T, want *Object", b)
		}
		if p, seen := pairs[x]; seen {
			if p != y {
				return errors.New("object identity differs")
			}
			return nil
		}
		pairs[x] = y
		if x.Class != y.Class || len(x.Props) != len(y.Props) {
			return fmt.Errorf("object %q/%d props != %q/%d props", x.Class, len(x.Props), y.Class, len(y.Props))
		}
		for i := range x.Props {
			if x.Props[i].Name != y.Props[i].Name {
				return fmt.Errorf("prop %d name %q != %q", i, x.Props[i].Name, y.Props[i].Name)
			}
			if err := equal(x.Props[i].Value, y.Props[i].Value, pairs); err != nil {
				return fmt.Errorf("->%q: %w", x.Props[i].Name, err)
			}
		}
		return nil
	}
	if a != b {
		return fmt.Errorf("%#v != %#v", a, b)
	}
	return nil
}

// Outcome is gen.php outcome(): a value, or the PHP exception class.
type Outcome struct {
	OK    bool   `json:"ok"`
	Error string `json:"error"`
	Desc  *Desc  `json:"desc"`
}

// HasBadClassName reports whether v holds an object whose class name
// unserialize() rejects. __PHP_Incomplete_Class_Name can rename a class to
// any string: PHP writes such a value and then cannot read it back.
func HasBadClassName(v serialize.Value) bool {
	return hasBadClassName(v, map[serialize.Value]bool{})
}

func hasBadClassName(v serialize.Value, seen map[serialize.Value]bool) bool {
	switch x := v.(type) {
	case *serialize.Array:
		if seen[x] {
			return false
		}
		seen[x] = true
		for _, e := range x.All() {
			if hasBadClassName(e, seen) {
				return true
			}
		}
	case *serialize.Object:
		if seen[x] {
			return false
		}
		seen[x] = true
		if x.Class == "" || x.Class[0] == '\\' {
			return true
		}
		for i := range len(x.Class) {
			c := x.Class[i]
			if !(c >= '0' && c <= '9' || c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c == '_' || c == '\\' || c >= 0x80) {
				return true
			}
		}
		for _, p := range x.Props {
			if hasBadClassName(p.Value, seen) {
				return true
			}
		}
	}
	return false
}
