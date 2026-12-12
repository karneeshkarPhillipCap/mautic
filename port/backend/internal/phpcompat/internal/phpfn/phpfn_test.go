package phpfn

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"os"
	"testing"
)

type fixture struct {
	URLEncode    [][2]string `json:"urlencode"`
	URLDecode    [][2]string `json:"urldecode"`
	Base64Decode [][2]string `json:"base64_decode"`
	Trim         [][2]string `json:"trim"`
	PackH        []struct {
		In  string `json:"in"`
		Hex string `json:"hex"`
		OK  bool   `json:"ok"`
	} `json:"pack_h"`
}

func load(t *testing.T) fixture {
	t.Helper()
	raw, err := os.ReadFile("../../testdata/phpfn.json")
	if err != nil {
		t.Fatalf("read fixture (run php testdata/gen.php): %v", err)
	}
	var f fixture
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	return f
}

func unb64(t *testing.T, s string) []byte {
	t.Helper()
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestAgainstPHP(t *testing.T) {
	f := load(t)
	for _, c := range f.URLEncode {
		in := unb64(t, c[0])
		if got := URLEncode(in); got != c[1] {
			t.Errorf("URLEncode(%q) = %q, PHP %q", in, got, c[1])
		}
	}
	for _, c := range f.URLDecode {
		in, want := unb64(t, c[0]), unb64(t, c[1])
		if got := URLDecode(string(in)); !bytes.Equal(got, want) {
			t.Errorf("URLDecode(%q) = %q, PHP %q", in, got, want)
		}
	}
	for _, c := range f.Base64Decode {
		in, want := unb64(t, c[0]), unb64(t, c[1])
		if got := Base64Decode(in); !bytes.Equal(got, want) {
			t.Errorf("Base64Decode(%q) = %q, PHP %q", in, got, want)
		}
	}
	for _, c := range f.Trim {
		in, want := unb64(t, c[0]), unb64(t, c[1])
		if got := Trim(in); !bytes.Equal(got, want) {
			t.Errorf("Trim(%q) = %q, PHP %q", in, got, want)
		}
	}
	for _, c := range f.PackH {
		got, ok := PackHex(c.In)
		if hex.EncodeToString(got) != c.Hex || ok != c.OK {
			t.Errorf("PackHex(%q) = %x %v, PHP %s %v", c.In, got, ok, c.Hex, c.OK)
		}
	}
}
