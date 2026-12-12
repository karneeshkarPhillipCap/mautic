package config

import (
	"errors"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// repoRoot is the Mautic checkout that holds port/backend.
func repoRoot(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Clean(filepath.Join(wd, "..", "..", "..", "..", ".."))
	if !isFile(filepath.Join(root, "app", "AppKernel.php")) {
		t.Skipf("Mautic checkout not found at %s", root)
	}
	return root
}

// evalStrict runs src as a strict file and returns the variables.
func evalStrict(t *testing.T, src string, env map[string]string) (map[string]Value, error) {
	t.Helper()
	stmts, err := parseFile("/x/test.php", src, modeStrict, nil)
	if err != nil {
		return nil, err
	}
	vars := map[string]Value{"parameters": NewArray()}
	s := &scope{file: "/x/test.php", src: src, vars: vars, env: lookupIn(env)}
	_, _, err = s.run(stmts)
	return vars, err
}

func mustJSON(t *testing.T, v Value) string {
	t.Helper()
	s, err := JSONEncode(v)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestParseLiterals(t *testing.T) {
	cases := []struct{ src, want string }{
		{`'a'`, `"a"`},
		{`"a\tb\x41\u{263A}\101"`, `"a\tbA\u263aA"`},
		{`'it\'s \n'`, `"it's \\n"`},
		{`1_000`, `1000`},
		{`0x1F`, `31`},
		{`0o17`, `15`},
		{`017`, `15`},
		{`0b101`, `5`},
		{`1.5e3`, `1500`},
		{`9223372036854775808`, `9.223372036854776e+18`},
		{`-5`, `-5`},
		{`true`, `true`},
		{`NULL`, `null`},
		{`[1, 2, 'k' => 3, 4]`, `{"0":1,"1":2,"k":3,"2":4}`},
		{`array(5 => 'a', 'b')`, `{"5":"a","6":"b"}`},
		{`['1' => 'a', '01' => 'b']`, `{"1":"a","01":"b"}`},
		{`[-5 => 'a', 'b']`, `{"-5":"a","-4":"b"}`},
		{`[true => 'a', null => 'b', 1.7 => 'c']`, ""},
		{`'a'.'b'. 1`, `"ab1"`},
		{`'x'. 1.5`, `"x1.5"`},
		{`(string) 0.1 + 0.2`, ""},
		{`(int) '12abc'`, `12`},
		{`(bool) '0'`, `false`},
		{`(float) '1e3'`, `1000`},
		{`0 ?: 'b'`, `"b"`},
		{`null ?? 'd'`, `"d"`},
		{`true ? 'y' : 'n'`, `"y"`},
		{`7 / 2`, `3.5`},
		{`8 / 2`, `4`},
		{`7 % 3`, `1`},
		{`PHP_INT_MAX + 1`, `9.223372036854776e+18`},
		{`[1, 2] + [5, 6, 7]`, `[1,2,7]`},
		{`__LINE__`, `1`},
		{`__DIR__`, `"\/x"`},
		{`dirname('/a/b/c', 2)`, `"\/a"`},
		{`\PHP_EOL`, `"\n"`},
	}
	for _, c := range cases {
		vars, err := evalStrict(t, "<?php $v = "+c.src+";", nil)
		if c.want == "" {
			if err == nil && c.src == `[true => 'a', null => 'b', 1.7 => 'c']` {
				t.Errorf("%s: want an error for a float key with a fraction", c.src)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: %v", c.src, err)
			continue
		}
		if got := mustJSON(t, vars["v"]); got != c.want {
			t.Errorf("%s = %s, want %s", c.src, got, c.want)
		}
	}
}

func TestParseFloatToString(t *testing.T) {
	// Probed with PHP 8.4: (string) of these floats.
	cases := map[float64]string{
		0.1 + 0.2:          "0.3",
		1e22:               "1.0E+22",
		123456789012345.0:  "1.2345678901234E+14",
		0.00001234:         "1.234E-5",
		100:                "100",
		1.5:                "1.5",
		1e15:               "1.0E+15",
		99999999999999.0:   "99999999999999",
		0.0001:             "0.0001",
		0.000123456789:     "0.000123456789",
		2.5e-5:             "2.5E-5",
		-1234.5678:         "-1234.5678",
		33333333.333333336: "33333333.333333",
	}
	for f, want := range cases {
		if got := FormatPHPFloat(f); got != want {
			t.Errorf("(string)%v = %q, want %q", f, got, want)
		}
	}
	if got := FormatPHPFloat(math.Copysign(0, -1)); got != "-0" {
		t.Errorf("(string)-0.0 = %q, want -0", got)
	}
}

func TestParseAssignments(t *testing.T) {
	src := `<?php
declare(strict_types=1);
// comment
# comment
/* block */
$parameters = ['a' => 1];
$parameters['b']['c'] = 'x';
$parameters['list'][] = 1;
$parameters['list'][] = 2;
$x = $parameters['a'];
$parameters['copy'] = $x;
$parameters['port'] = getenv('DB_PORT');
$parameters['none'] = getenv('NOPE');
$parameters['fallback'] = getenv('NOPE') ?: 'dflt';
$parameters['isset'] = $parameters['missing'] ?? 'no';
?>`
	vars, err := evalStrict(t, src, map[string]string{"DB_PORT": "3307"})
	if err != nil {
		t.Fatal(err)
	}
	got := mustJSON(t, vars["parameters"])
	want := `{"a":1,"b":{"c":"x"},"list":[1,2],"copy":1,"port":"3307","none":false,"fallback":"dflt","isset":"no"}`
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

func TestParseCopyOnAssign(t *testing.T) {
	vars, err := evalStrict(t, `<?php $a = [1]; $b = $a; $b[] = 2;`, nil)
	if err != nil {
		t.Fatal(err)
	}
	if mustJSON(t, vars["a"]) != `[1]` || mustJSON(t, vars["b"]) != `[1,2]` {
		t.Errorf("arrays must be values: a=%s b=%s", mustJSON(t, vars["a"]), mustJSON(t, vars["b"]))
	}
}

func TestParseRejects(t *testing.T) {
	cases := map[string]string{
		`<?php $p = foo();`:                    "not supported",
		`<?php $p = Foo::BAR;`:                 "class constants",
		`<?php $p = "a $x";`:                   "interpolation",
		"<?php $p = <<<EOT\nx\nEOT;":           "heredoc",
		`<?php include 'x.php';`:               "unsupported statement",
		`<?php if (true) { $a = 1; }`:          "unsupported statement",
		`<?php $p = [1, 2`:                     "",
		`<?php $p = 1 ? 2 : 3 ? 4 : 5;`:        "parentheses",
		`<?php $p = $undefined;`:               "undefined",
		`<?php $p = 'a' + 1;`:                  "",
		`<?php $p = [...$a];`:                  "unpacking",
		`<?php $p = 1; echo $p;`:               "unsupported statement",
		`<?php $p = function() { return 1; };`: "",
		`<?php $p = \Foo::bar();`:              "",
		`plain text`:                           "<?php",
	}
	for src, msg := range cases {
		_, err := evalStrict(t, src, nil)
		if err == nil {
			t.Errorf("%q: want an error", src)
			continue
		}
		if msg != "" && !strings.Contains(err.Error(), msg) {
			t.Errorf("%q: error %q does not say %q", src, err, msg)
		}
		var pe *PosError
		if !errors.As(err, &pe) || pe.Line < 1 {
			t.Errorf("%q: error %v has no position", src, err)
		}
	}
}

func TestParseErrorPosition(t *testing.T) {
	_, err := evalStrict(t, "<?php\n$parameters = [\n  'a' => foo(),\n];", nil)
	var pe *PosError
	if !errors.As(err, &pe) {
		t.Fatalf("want a PosError, got %v", err)
	}
	if pe.Line != 3 || pe.File != "/x/test.php" {
		t.Errorf("got %s:%d, want /x/test.php:3", pe.File, pe.Line)
	}
}

// TestRepoLocalFixtures parses the committed local.php files of the repo.
func TestRepoLocalFixtures(t *testing.T) {
	root := repoRoot(t)
	cases := map[string]string{
		".ddev/local.config.php.dist":                                                  `"db_host":"db","db_table_prefix":null,"db_port":3306`,
		".github/ci-files/local.php":                                                   `"db_port":"3310"`,
		"app/bundles/CoreBundle/Tests/Unit/Loader/TestRoot/config/local.php":           `{"mailer_dsn":"foobar.com"}`,
		"app/bundles/CoreBundle/Tests/Unit/Helper/resource/paths/config/local.php":     `[]`,
		"app/bundles/CoreBundle/Tests/Unit/Helper/resource/paths/app/config/local.php": `[]`,
	}
	for rel, want := range cases {
		f := filepath.Join(root, rel)
		vars := map[string]Value{"parameters": NewArray()}
		if err := includeStrict(f, vars, lookupIn(map[string]string{"DB_PORT": "3310"})); err != nil {
			t.Errorf("%s: %v", rel, err)
			continue
		}
		if got := mustJSON(t, vars["parameters"]); !strings.Contains(got, want) {
			t.Errorf("%s: got %s, want it to contain %s", rel, got, want)
		}
	}
}

// TestRepoLocalConfigParses checks that the real config/local.php of this
// checkout is in the supported subset. It prints no values: the file
// holds secrets.
func TestRepoLocalConfigParses(t *testing.T) {
	f := filepath.Join(repoRoot(t), "config", "local.php")
	if !isFile(f) {
		t.Skip("no config/local.php")
	}
	vars := map[string]Value{"parameters": NewArray()}
	if err := includeStrict(f, vars, func(string) (string, bool) { return "", false }); err != nil {
		var pe *PosError
		if errors.As(err, &pe) {
			t.Fatalf("config/local.php line %d is outside the supported PHP subset", pe.Line)
		}
		t.Fatal("config/local.php cannot be read")
	}
	if _, ok := vars["parameters"].(*Array); !ok {
		t.Fatal("$parameters is not an array")
	}
}

func TestArrayKeys(t *testing.T) {
	a := NewArray()
	a.SetStr("10", "a")
	a.SetStr("x", "b")
	a.Append("c")
	a.SetStr("-0", "d")
	a.SetStr("9223372036854775808", "e")
	got := mustJSON(t, a)
	want := `{"10":"a","x":"b","11":"c","-0":"d","9223372036854775808":"e"}`
	if got != want {
		t.Errorf("got %s, want %s", got, want)
	}
	if k := a.Keys()[0]; !k.IsInt {
		t.Errorf("'10' must be an int key")
	}
	m := Merge(a, a)
	if mustJSON(t, m) != `{"0":"a","x":"b","1":"c","-0":"d","9223372036854775808":"e","2":"a","3":"c"}` {
		t.Errorf("array_merge renumbers int keys: %s", mustJSON(t, m))
	}
}
