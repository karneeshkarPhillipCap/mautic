package doctrinearray

import (
	"bytes"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"

	"mauticgo/internal/phpcompat/internal/phptest"
	"mauticgo/internal/phpcompat/serialize"
)

// The fixtures come from testdata/gen.php, run with the real PHP CLI and the
// copy of ArrayType in testdata/mautic.php.

type phpCase struct {
	Null     bool          `json:"null"`
	InB64    string        `json:"in_b64"`
	Desc     *phptest.Desc `json:"desc"`
	ReserB64 *string       `json:"reser_b64"`
}

type fixture struct {
	ToDB []struct {
		Name   string       `json:"name"`
		Desc   phptest.Desc `json:"desc"`
		OK     bool         `json:"ok"`
		Error  string       `json:"error"`
		OutB64 string       `json:"out_b64"`
	} `json:"to_db"`
	ToPHP     []phpCase `json:"to_php"`
	Mutations []phpCase `json:"mutations"`
}

func load(t testing.TB) fixture {
	t.Helper()
	var f fixture
	phptest.Load(t, "doctrinearray.json", &f)
	return f
}

func TestToDatabaseGolden(t *testing.T) {
	for _, c := range load(t).ToDB {
		got, err := ToDatabase(phptest.Build(t, c.Desc))
		if !c.OK {
			if !errors.Is(err, ErrNullByte) {
				t.Errorf("%s: PHP throws %s, Go gives %q, %v", c.Name, c.Error, got, err)
			}
			continue
		}
		if want := phptest.B64(t, c.OutB64); err != nil || !bytes.Equal(got, want) {
			t.Errorf("%s: ToDatabase = %q, %v; PHP %q", c.Name, got, err, want)
		}
	}
}

func TestToDatabaseNil(t *testing.T) {
	if got, err := ToDatabase(nil); err != nil || string(got) != "N;" {
		t.Fatalf("ToDatabase(nil) = %q, %v", got, err)
	}
}

func TestToPHPGolden(t *testing.T) {
	f := load(t)
	for _, c := range slices.Concat(f.ToPHP, f.Mutations) {
		checkToPHP(t, c)
	}
}

func checkToPHP(t *testing.T, c phpCase) {
	t.Helper()
	in := phptest.B64(t, c.InB64)
	got, err := ToPHP(in, !c.Null)
	if err != nil {
		t.Errorf("ToPHP(%q): %v", in, err)
		return
	}
	if c.Desc != nil {
		if err := phptest.Equal(phptest.Build(t, *c.Desc), got); err != nil {
			t.Errorf("ToPHP(%q) differs from PHP: %v", in, err)
		}
	}
	if c.ReserB64 == nil {
		if _, isArray := got.(*serialize.Array); isArray {
			t.Errorf("ToPHP(%q) gives an array, PHP does not", in)
		}
		return
	}
	// The bytes that PHP writes back for the value. An R: to a scalar is the
	// one known difference: PHP keeps the reference, Go copies the scalar.
	want := phptest.B64(t, *c.ReserB64)
	if bytes.Contains(want, []byte("R:")) {
		return
	}
	if out, err := ToDatabase(got); err == nil && !bytes.Equal(out, want) {
		t.Errorf("ToDatabase(ToPHP(%q)) = %q, PHP %q", in, out, want)
	}
}

func TestToPHPNull(t *testing.T) {
	if v, err := ToPHP(nil, false); err != nil || v != (serialize.Null{}) {
		t.Fatalf("ToPHP(NULL) = %#v, %v", v, err)
	}
}

func TestToPHPCycle(t *testing.T) {
	if v, err := ToPHP([]byte("a:1:{i:0;R:1;}"), true); !errors.Is(err, serialize.ErrCycle) || v != nil {
		t.Fatalf("ToPHP(recursive array) = %#v, %v", v, err)
	}
}

// TestColumnsMatchSource compares Columns with a scan of the entity source.
// columns_gen.go comes from the Doctrine metadata (testdata/gencolumns.php),
// which needs the full PHP 8.4 application. This scan finds the same
// columns without PHP, so a new or removed 'array' column fails here.
func TestColumnsMatchSource(t *testing.T) {
	_, file, _, _ := runtime.Caller(0)
	root := filepath.Join(filepath.Dir(file), "..", "..", "..", "..", "..")
	if _, err := os.Stat(filepath.Join(root, "app", "bundles")); err != nil {
		t.Skipf("Mautic source not found at %s", root)
	}
	var (
		columnRe = regexp.MustCompile(`#\[ORM\\Column\(([^\]]*?type:\s*(?:'array'|ArrayType::ARRAY)[^\]]*?)\)\]`)
		nameRe   = regexp.MustCompile(`name:\s*'([^']+)'`)
		propRe   = regexp.MustCompile(`\$(\w+)`)
		tableRe  = regexp.MustCompile(`#\[ORM\\Table\(\s*name:\s*(?:'([^']+)'|self::TABLE_NAME)`)
		constRe  = regexp.MustCompile(`const\s+(?:string\s+)?TABLE_NAME\s*=\s*'([^']+)'`)
		nsRe     = regexp.MustCompile(`(?m)^namespace\s+([^;]+);`)
		classRe  = regexp.MustCompile(`(?m)^(?:final\s+|abstract\s+)?(class|trait)\s+(\w+)`)
		useRe    = regexp.MustCompile(`(?m)^\s+use\s+(\w+)\s*;`)
	)
	type entity struct{ fqcn, table, src string }
	var entities []entity
	traitCols := map[string][]Column{} // short trait name -> columns
	var got []Column
	for _, dir := range []string{"app/bundles", "plugins"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".php") || strings.Contains(path, "/Tests/") {
				return err
			}
			raw, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			src := string(raw)
			c := classRe.FindStringSubmatch(src)
			if c == nil {
				return nil
			}
			fqcn := c[2]
			if ns := nsRe.FindStringSubmatch(src); ns != nil {
				fqcn = ns[1] + `\` + c[2]
			}
			table := ""
			if m := tableRe.FindStringSubmatch(src); m != nil {
				table = m[1]
				if table == "" {
					if k := constRe.FindStringSubmatch(src); k != nil {
						table = k[1]
					}
				}
			}
			var cols []Column
			for _, m := range columnRe.FindAllStringSubmatchIndex(src, -1) {
				attr := src[m[2]:m[3]]
				prop := propRe.FindStringSubmatch(src[m[1]:])[1]
				col := prop
				if n := nameRe.FindStringSubmatch(attr); n != nil {
					col = n[1]
				}
				cols = append(cols, Column{Column: col, Field: prop, Nullable: strings.Contains(attr, "nullable: true")})
			}
			if c[1] == "trait" {
				traitCols[c[2]] = cols
				return nil
			}
			if table != "" {
				entities = append(entities, entity{fqcn, table, src})
			}
			for _, col := range cols {
				col.Table, col.Entity = table, fqcn
				got = append(got, col)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, e := range entities {
		for _, u := range useRe.FindAllStringSubmatch(e.src, -1) {
			for _, col := range traitCols[u[1]] {
				col.Table, col.Entity = e.table, e.fqcn
				got = append(got, col)
			}
		}
	}
	cmp := func(a, b Column) int {
		return strings.Compare(a.Table+"\x00"+a.Column, b.Table+"\x00"+b.Column)
	}
	slices.SortFunc(got, cmp)
	if !slices.IsSortedFunc(Columns, cmp) {
		t.Error("Columns is not sorted by table and column")
	}
	if !slices.Equal(got, Columns) {
		for _, c := range got {
			if !slices.Contains(Columns, c) {
				t.Errorf("in the source, not in Columns: %+v", c)
			}
		}
		for _, c := range Columns {
			if !slices.Contains(got, c) {
				t.Errorf("in Columns, not in the source: %+v", c)
			}
		}
		t.Error("run testdata/gencolumns.php again")
	}
}

func FuzzToPHP(f *testing.F) {
	fx := load(f)
	for _, c := range fx.ToPHP {
		if !c.Null {
			f.Add(mustB64(c.InB64))
		}
	}
	f.Fuzz(func(t *testing.T, in []byte) {
		v, err := ToPHP(in, true)
		if err != nil {
			if v != nil || !errors.Is(err, serialize.ErrCycle) {
				t.Fatalf("ToPHP(%q) = %#v, %v", in, v, err)
			}
			return
		}
		if v == nil {
			t.Fatalf("ToPHP(%q) gives nil", in)
		}
		a, ok := v.(*serialize.Array)
		if !ok || phptest.HasBadClassName(a) {
			return
		}
		// An array that ToPHP gives, ToDatabase writes and ToPHP reads back
		// as the same value, unless it holds a NUL byte.
		out, err := ToDatabase(a)
		if errors.Is(err, ErrNullByte) {
			return
		}
		if err != nil {
			t.Fatalf("ToDatabase(ToPHP(%q)): %v", in, err)
		}
		back, err := ToPHP(out, true)
		if err != nil {
			t.Fatalf("ToPHP(%q): %v", out, err)
		}
		if err := phptest.Equal(a, back); err != nil {
			t.Fatalf("round trip of %q through %q: %v", in, out, err)
		}
	})
}

func mustB64(s string) []byte {
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		panic(err)
	}
	return b
}
