package serialize_test

import (
	"bytes"
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"

	"mauticgo/internal/phpcompat/internal/phptest"
	"mauticgo/internal/phpcompat/serialize"
)

// The fixtures come from testdata/gen.php, run with the real PHP CLI.

type fixture struct {
	PHPVersion string `json:"php_version"`
	Marshal    []struct {
		Name   string       `json:"name"`
		Desc   phptest.Desc `json:"desc"`
		SerB64 string       `json:"ser_b64"`
	} `json:"marshal"`
	Unserialize    []unserCase `json:"unserialize"`
	InProgressRefs []struct {
		InB64 string `json:"in_b64"`
	} `json:"in_progress_refs"`
	Mutations        []unserCase `json:"mutations"`
	SerializerDecode []struct {
		InB64 string `json:"in_b64"`
		phptest.Outcome
	} `json:"serializer_decode"`
	Floats []struct {
		Bits string `json:"bits"`
		Text string `json:"text"`
	} `json:"floats"`
}

type unserCase struct {
	InB64    string        `json:"in_b64"`
	OK       bool          `json:"ok"`
	Warnings []string      `json:"warnings"`
	Desc     *phptest.Desc `json:"desc"`
	ReserB64 string        `json:"reser_b64"`
	Rep      *struct {
		Pre string `json:"pre"`
		N   int    `json:"n"`
		Mid string `json:"mid"`
		Suf string `json:"suf"`
	} `json:"rep"`
}

var loaded *fixture

func load(t testing.TB) *fixture {
	t.Helper()
	if loaded == nil {
		var f fixture
		phptest.Load(t, "serialize.json", &f)
		loaded = &f
	}
	return loaded
}

func b64(t testing.TB, s string) []byte {
	t.Helper()
	return phptest.B64(t, s)
}

func (c unserCase) input(t *testing.T) []byte {
	if c.Rep != nil {
		r := c.Rep
		return []byte(strings.Repeat(r.Pre, r.N) + r.Mid + strings.Repeat(r.Suf, r.N))
	}
	return b64(t, c.InB64)
}

var kindName = map[serialize.WarningKind]string{
	serialize.WarnExtraData:      "extra_data",
	serialize.WarnIntRange:       "int_range",
	serialize.WarnNoUnserializer: "no_unserializer",
	serialize.DeprecatedSFormat:  "s_deprecated",
}

func TestMarshalGolden(t *testing.T) {
	f := load(t)
	t.Logf("fixtures from PHP %s", f.PHPVersion)
	for _, c := range f.Marshal {
		t.Run(c.Name, func(t *testing.T) {
			v := phptest.Build(t, c.Desc)
			got, err := serialize.Marshal(v)
			if err != nil {
				t.Fatal(err)
			}
			want := b64(t, c.SerB64)
			if !bytes.Equal(got, want) {
				t.Fatalf("Marshal\n got %q\nwant %q", got, want)
			}
			back, err := serialize.Unmarshal(want)
			if err != nil {
				t.Fatalf("serialize.Unmarshal(PHP output): %v", err)
			}
			if err := phptest.Equal(v, back); err != nil {
				t.Fatalf("round trip: %v", err)
			}
		})
	}
}

// checkCase compares Decode with what PHP unserialize() did for one input.
func checkCase(t *testing.T, c unserCase) {
	t.Helper()
	in := c.input(t)
	name := fmt.Sprintf("%.120q", in)
	v, warns, err := serialize.Decode(in)
	if !c.OK {
		if err == nil {
			t.Errorf("%s: PHP fails, Go gives %#v", name, v)
		} else if !errors.As(err, new(*serialize.SyntaxError)) {
			t.Errorf("%s: want *serialize.SyntaxError, got %v", name, err)
		}
		return
	}
	if err != nil {
		t.Errorf("%s: PHP accepts, Go: %v", name, err)
		return
	}
	var gotW []string
	for _, w := range warns {
		gotW = append(gotW, kindName[w.Kind])
	}
	if strings.Join(gotW, ",") != strings.Join(c.Warnings, ",") {
		t.Errorf("%s: warnings %v, PHP %v", name, gotW, c.Warnings)
	}
	if c.Desc == nil {
		return
	}
	if err := phptest.Equal(phptest.Build(t, *c.Desc), v); err != nil {
		t.Errorf("%s: value differs from PHP: %v", name, err)
		return
	}
	got, err := serialize.Marshal(v)
	if err != nil {
		t.Errorf("%s: Marshal: %v", name, err)
		return
	}
	want := b64(t, c.ReserB64)
	// PHP keeps an R: reference to a scalar as a reference and writes it
	// as R:N again. Go copies scalars, so only then may the bytes differ.
	if !bytes.Equal(got, want) && !bytes.Contains(want, []byte("R:")) {
		t.Errorf("%s: serialize.Marshal(Decode) = %q, PHP serialize(unserialize) = %q", name, got, want)
	}
}

func TestDecodeGolden(t *testing.T) {
	for _, c := range load(t).Unserialize {
		checkCase(t, c)
	}
}

// TestDecodeMutations is a differential test: seeded random edits of valid
// inputs, decoded by PHP and by Go.
func TestDecodeMutations(t *testing.T) {
	for _, c := range load(t).Mutations {
		checkCase(t, c)
	}
}

func TestDecodeRejectsRecursiveArray(t *testing.T) {
	for _, c := range load(t).InProgressRefs {
		in := b64(t, c.InB64)
		if _, _, err := serialize.Decode(in); !errors.Is(err, serialize.ErrCycle) {
			t.Errorf("%q: want serialize.ErrCycle, got %v", in, err)
		}
	}
}

func TestAppendFloatGolden(t *testing.T) {
	for _, c := range load(t).Floats {
		f := phptest.FloatBits(t, c.Bits)
		if got := string(serialize.AppendFloat(nil, f)); got != c.Text {
			t.Errorf("serialize.AppendFloat(%v [%s]) = %q, PHP %q", f, c.Bits, got, c.Text)
		}
	}
}

func TestSerializerDecodeGolden(t *testing.T) {
	for _, c := range load(t).SerializerDecode {
		in := b64(t, c.InB64)
		v, err := serialize.SerializerDecode(in)
		switch {
		case c.OK && err != nil:
			t.Errorf("%q: PHP accepts, Go: %v", in, err)
		case c.OK:
			if err := phptest.Equal(phptest.Build(t, *c.Desc), v); err != nil {
				t.Errorf("%q: %v", in, err)
			}
		case c.Error == "InvalidArgumentException" && !errors.Is(err, serialize.ErrContainsObject):
			t.Errorf("%q: PHP throws %s, Go: %v", in, c.Error, err)
		case err == nil:
			t.Errorf("%q: PHP throws %s, Go accepts", in, c.Error)
		}
	}
}

func TestSharedArrayMarshalsAsReference(t *testing.T) {
	// One R: target used many times must not grow when written again.
	in := "a:4:{i:0;a:2:{i:0;i:1;i:1;i:2;}i:1;R:2;i:2;R:2;i:3;R:2;}"
	v, err := serialize.Unmarshal([]byte(in))
	if err != nil {
		t.Fatal(err)
	}
	out, err := serialize.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != in {
		t.Fatalf("got %q", out)
	}
}

func TestArrayAppendAndKeys(t *testing.T) {
	a := serialize.NewArray()
	a.Set(serialize.IntKey(-5), serialize.String("x"))
	if err := a.Append(serialize.String("y")); err != nil {
		t.Fatal(err)
	}
	a.Set(serialize.StrKey("x"), serialize.Int(1))
	a.Set(serialize.StrKey("05"), serialize.Int(2))
	a.Set(serialize.StrKey("7"), serialize.Int(3))
	if err := a.Append(serialize.Int(4)); err != nil {
		t.Fatal(err)
	}
	a.Delete(serialize.IntKey(8))
	if err := a.Append(serialize.Int(5)); err != nil {
		t.Fatal(err)
	}
	got, _ := serialize.Marshal(a)
	want := `a:6:{i:-5;s:1:"x";i:-4;s:1:"y";s:1:"x";i:1;s:2:"05";i:2;i:7;i:3;i:9;i:5;}`
	if string(got) != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
	b := serialize.NewArray()
	b.Set(serialize.IntKey(math.MaxInt64), serialize.Int(1))
	if err := b.Append(serialize.Int(2)); !errors.Is(err, serialize.ErrNextIndexOccupied) {
		t.Fatalf("want serialize.ErrNextIndexOccupied, got %v", err)
	}
	var zero serialize.Array
	zero.Set(serialize.StrKey("k"), serialize.Null{})
	if s, _ := serialize.Marshal(&zero); string(s) != `a:1:{s:1:"k";N;}` {
		t.Fatalf("zero serialize.Array: %s", s)
	}
}

func TestMarshalErrors(t *testing.T) {
	a := serialize.NewArray()
	a.Set(serialize.IntKey(0), a)
	for _, v := range []serialize.Value{nil, (*serialize.Array)(nil), (*serialize.Object)(nil), a} {
		if _, err := serialize.Marshal(v); err == nil {
			t.Errorf("serialize.Marshal(%T) gave no error", v)
		}
	}
}

func TestUnmarshalFailsOnWarning(t *testing.T) {
	for _, in := range []string{"i:1;x", "i:99999999999999999999;", `C:1:"A":0:{}`} {
		if _, err := serialize.Unmarshal([]byte(in)); err == nil {
			t.Errorf("serialize.Unmarshal(%q) gave no error", in)
		}
		if _, _, err := serialize.Decode([]byte(in)); err != nil {
			t.Errorf("serialize.Decode(%q): %v", in, err)
		}
	}
}

func FuzzDecode(f *testing.F) {
	for _, c := range load(f).Unserialize {
		if c.Rep == nil {
			f.Add(b64(f, c.InB64))
		}
	}
	for _, c := range load(f).Marshal {
		f.Add(b64(f, c.SerB64))
	}
	f.Fuzz(func(t *testing.T, in []byte) {
		v, warns, err := serialize.Decode(in)
		if err != nil {
			if v != nil || warns != nil {
				t.Fatal("value or warnings with an error")
			}
			return
		}
		out, err := serialize.Marshal(v)
		if err != nil {
			t.Fatalf("serialize.Marshal(serialize.Decode(%q)): %v", in, err)
		}
		if phptest.HasBadClassName(v) {
			// __PHP_Incomplete_Class_Name can rename a class to any string.
			// PHP writes it and then cannot read it back; Go does the same.
			return
		}
		// What Go writes, Go reads back with no warnings and the same value.
		v2, err := serialize.Unmarshal(out)
		if err != nil {
			t.Fatalf("serialize.Unmarshal(%q) from %q: %v", out, in, err)
		}
		if err := phptest.Equal(v, v2); err != nil {
			t.Fatalf("round trip of %q: %v", in, err)
		}
		out2, err := serialize.Marshal(v2)
		if err != nil || !bytes.Equal(out, out2) {
			t.Fatalf("Marshal not stable: %q then %q (%v)", out, out2, err)
		}
	})
}
