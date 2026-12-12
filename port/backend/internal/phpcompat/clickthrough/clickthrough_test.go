package clickthrough

import (
	"bytes"
	"errors"
	"testing"

	"mauticgo/internal/phpcompat/internal/phptest"
	"mauticgo/internal/phpcompat/serialize"
)

// The fixtures come from testdata/gen.php, run with the real PHP CLI.

type fixture struct {
	Encode []struct {
		Name string       `json:"name"`
		Desc phptest.Desc `json:"desc"`
		Out  string       `json:"out"`
	} `json:"encode"`
	Decode []struct {
		Name      string `json:"name"`
		In        string `json:"in"`
		URLDecode bool   `json:"url_decode"`
		phptest.Outcome
	} `json:"decode"`
}

func load(t testing.TB) fixture {
	t.Helper()
	var f fixture
	phptest.Load(t, "clickthrough.json", &f)
	return f
}

func TestEncodeGolden(t *testing.T) {
	for _, c := range load(t).Encode {
		got, err := Encode(phptest.Build(t, c.Desc).(*serialize.Array))
		if err != nil {
			t.Fatal(err)
		}
		if got != c.Out {
			t.Errorf("%s: Encode = %q, PHP %q", c.Name, got, c.Out)
		}
	}
}

func TestDecodeGolden(t *testing.T) {
	for _, c := range load(t).Decode {
		got, err := Decode(c.In, c.URLDecode)
		if !c.OK {
			if !errors.Is(err, ErrInvalid) {
				t.Errorf("%s: PHP throws %s, Go gives %v, %v", c.Name, c.Error, got, err)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: PHP accepts, Go: %v", c.Name, err)
			continue
		}
		if err := phptest.Equal(phptest.Build(t, *c.Desc), got); err != nil {
			t.Errorf("%s: Decode differs from PHP: %v", c.Name, err)
		}
	}
}

func TestEncodeNil(t *testing.T) {
	if s, err := Encode(nil); err != nil || s != "YTowOnt9" {
		t.Fatalf("Encode(nil) = %q, %v", s, err)
	}
}

func FuzzDecode(f *testing.F) {
	for _, c := range load(f).Decode {
		f.Add(c.In, c.URLDecode)
	}
	f.Fuzz(func(t *testing.T, s string, urlDecode bool) {
		a, err := Decode(s, urlDecode)
		if err != nil {
			if a != nil || !errors.Is(err, ErrInvalid) {
				t.Fatalf("bad error result: %v, %v", a, err)
			}
			return
		}
		enc, err := Encode(a)
		if err != nil {
			t.Fatalf("Encode(Decode(%q)): %v", s, err)
		}
		ser, _ := serialize.Marshal(a)
		if bytes.Contains(ser, []byte(`O:`)) {
			// A C: object decodes to an *Object, which writes as O:, and
			// Decode rejects O: input. PHP does the same.
			return
		}
		b, err := Decode(enc, true)
		if err != nil {
			t.Fatalf("Decode(Encode(...)) of %q: %v", s, err)
		}
		if err := phptest.Equal(a, b); err != nil {
			t.Fatalf("round trip of %q: %v", s, err)
		}
	})
}
