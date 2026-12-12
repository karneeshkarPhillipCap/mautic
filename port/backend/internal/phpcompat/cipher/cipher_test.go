package cipher_test

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"mauticgo/internal/phpcompat/cipher"
	"mauticgo/internal/phpcompat/internal/phptest"
	"mauticgo/internal/phpcompat/serialize"
)

const testKey = "68c7e75470c02cba06dd543431411e0de94e04fdf2b3a2eac05957060edb66d0" // app/config/config_test.php

type fixture struct {
	Encrypt []struct {
		Name      string          `json:"name"`
		Key       string          `json:"key"`
		IVB64     string          `json:"iv_b64"`
		Desc      phptest.Desc    `json:"desc"`
		Out       string          `json:"out"`
		Decrypted phptest.Outcome `json:"decrypted"`
	} `json:"encrypt"`
	Decrypt []struct {
		Name         string `json:"name"`
		Key          string `json:"key"`
		Data         string `json:"data"`
		CipherFailed bool   `json:"cipher_failed"`
		phptest.Outcome
	} `json:"decrypt"`
	OpenSSL []struct {
		MsgB64       string `json:"msg_b64"`
		Key          string `json:"key"`
		IVB64        string `json:"iv_b64"`
		Out          string `json:"out"`
		OK           bool   `json:"ok"`
		DecryptedB64 string `json:"decrypted_b64"`
	} `json:"openssl"`
}

func load(t *testing.T) fixture {
	t.Helper()
	var f fixture
	phptest.Load(t, "cipher.json", &f)
	return f
}

func TestEncryptGolden(t *testing.T) {
	for _, c := range load(t).Encrypt {
		v := phptest.Build(t, c.Desc)
		got, err := cipher.EncryptWithIV(c.Key, v, phptest.B64(t, c.IVB64))
		if err != nil {
			t.Fatalf("%s: %v", c.Name, err)
		}
		if got != c.Out {
			t.Errorf("%s:\n got %s\nwant %s", c.Name, got, c.Out)
		}
		back, err := cipher.Decrypt(c.Key, c.Out)
		if err != nil {
			t.Errorf("%s: Decrypt(PHP output): %v", c.Name, err)
			continue
		}
		if err := phptest.Equal(v, back); err != nil {
			t.Errorf("%s: %v", c.Name, err)
		}
	}
}

func TestDecryptGolden(t *testing.T) {
	for _, c := range load(t).Decrypt {
		got, err := cipher.Decrypt(c.Key, c.Data)
		switch {
		case c.CipherFailed:
			// PHP returns false.
			if !errors.Is(err, cipher.ErrDecrypt) {
				t.Errorf("%s: PHP returns false, Go: %v, %v", c.Name, got, err)
			}
		case !c.OK:
			// PHP Serializer::decode throws on the plaintext.
			if err == nil || errors.Is(err, cipher.ErrDecrypt) {
				t.Errorf("%s: PHP throws %s, Go: %v, %v", c.Name, c.Error, got, err)
			}
		case err != nil:
			t.Errorf("%s: PHP accepts, Go: %v", c.Name, err)
		default:
			if err := phptest.Equal(phptest.Build(t, *c.Desc), got); err != nil {
				t.Errorf("%s: %v", c.Name, err)
			}
		}
	}
}

func TestOpenSSLGolden(t *testing.T) {
	for _, c := range load(t).OpenSSL {
		msg, iv := phptest.B64(t, c.MsgB64), phptest.B64(t, c.IVB64)
		enc, err := cipher.OpenSSLEncrypt(msg, c.Key, iv)
		if err != nil || enc != c.Out {
			t.Errorf("OpenSSLEncrypt(%q) = %q, %v; PHP %q", msg, enc, err, c.Out)
		}
		dec, err := cipher.OpenSSLDecrypt([]byte(c.Out), c.Key, iv)
		if !c.OK {
			if !errors.Is(err, cipher.ErrDecrypt) {
				t.Errorf("OpenSSLDecrypt(%q): PHP throws, Go: %q, %v", msg, dec, err)
			}
			continue
		}
		if err != nil || !bytes.Equal(dec, phptest.B64(t, c.DecryptedB64)) {
			t.Errorf("OpenSSLDecrypt(%q) = %q, %v", msg, dec, err)
		}
	}
}

func TestGenerateKey(t *testing.T) {
	k, err := cipher.GenerateKey()
	if err != nil || len(k) != 64 || strings.Trim(k, "0123456789abcdef") != "" {
		t.Fatalf("GenerateKey() = %q, %v", k, err)
	}
	v := serialize.String("x")
	enc, err := cipher.Encrypt(k, v)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := cipher.Decrypt(k, enc); err != nil || got != v {
		t.Fatalf("round trip: %v, %v", got, err)
	}
}

// phpVerify runs testdata/verify.php with the host PHP CLI.
func phpVerify(t *testing.T, reqs []map[string]string) []map[string]any {
	t.Helper()
	php, err := exec.LookPath("php")
	if err != nil {
		t.Skip("php is not on PATH")
	}
	if err := exec.Command(php, "-r", "exit(extension_loaded('openssl') ? 0 : 1);").Run(); err != nil {
		t.Skip("php has no openssl extension")
	}
	_, file, _, _ := runtime.Caller(0)
	script := filepath.Join(filepath.Dir(file), "..", "testdata", "verify.php")
	in, err := json.Marshal(reqs)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(php, script)
	cmd.Stdin = bytes.NewReader(in)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("verify.php: %v\n%s", err, stderr.String())
	}
	var res []map[string]any
	if err := json.Unmarshal(out, &res); err != nil {
		t.Fatalf("verify.php output: %v\n%s", err, out)
	}
	if len(res) != len(reqs) {
		t.Fatalf("verify.php gave %d results for %d requests", len(res), len(reqs))
	}
	return res
}

func liveValues() []serialize.Value {
	nested := serialize.NewArray()
	nested.Set(serialize.StrKey("client_id"), serialize.String("1_abc"))
	nested.Set(serialize.StrKey("client_secret"), serialize.String("s3cr3t+/=\x00\xff"))
	nested.Set(serialize.StrKey("expires"), serialize.Int(1765400000))
	nested.Set(serialize.StrKey("list"), serialize.List(serialize.Float(0.1), serialize.Null{}, serialize.Bool(true)))
	return []serialize.Value{
		nested,
		serialize.String(""),
		serialize.String("pässwörd 🔑"),
		serialize.String(strings.Repeat("0123456789abcdef", 100)),
		serialize.Int(-7),
		serialize.Null{},
	}
}

// TestGoEncryptPHPDecrypt: values that Go encrypts, PHP EncryptionHelper decrypts.
func TestGoEncryptPHPDecrypt(t *testing.T) {
	keys := []string{testKey, "", "abc", strings.ToUpper(testKey)}
	var reqs []map[string]string
	var want [][]byte
	for _, k := range keys {
		for _, v := range liveValues() {
			enc, err := cipher.Encrypt(k, v)
			if err != nil {
				t.Fatal(err)
			}
			ser, _ := serialize.Marshal(v)
			reqs = append(reqs, map[string]string{"op": "decrypt", "key": k, "data": enc})
			want = append(want, ser)
		}
	}
	for i, r := range phpVerify(t, reqs) {
		if r["ok"] != true {
			t.Errorf("PHP decrypt %d failed: %v", i, r)
			continue
		}
		got, _ := base64.StdEncoding.DecodeString(r["ser_b64"].(string))
		if !bytes.Equal(got, want[i]) {
			t.Errorf("PHP decrypt %d: got %q, want %q", i, got, want[i])
		}
	}
}

// TestPHPEncryptGoDecrypt: values that PHP EncryptionHelper encrypts (random IV), Go decrypts.
func TestPHPEncryptGoDecrypt(t *testing.T) {
	keys := []string{testKey, "", "abc"}
	var reqs []map[string]string
	var want []serialize.Value
	for _, k := range keys {
		for _, v := range liveValues() {
			ser, _ := serialize.Marshal(v)
			reqs = append(reqs, map[string]string{"op": "encrypt", "key": k, "ser_b64": base64.StdEncoding.EncodeToString(ser)})
			want = append(want, v)
		}
	}
	for i, r := range phpVerify(t, reqs) {
		if r["ok"] != true {
			t.Fatalf("PHP encrypt %d failed: %v", i, r)
		}
		got, err := cipher.Decrypt(reqs[i]["key"], r["data"].(string))
		if err != nil {
			t.Errorf("Go decrypt %d: %v", i, err)
			continue
		}
		if err := phptest.Equal(want[i], got); err != nil {
			t.Errorf("Go decrypt %d: %v", i, err)
		}
	}
}

func TestDecryptBadInput(t *testing.T) {
	for _, in := range []string{"", "abc", "|", "a|b"} {
		if _, err := cipher.Decrypt(testKey, in); !errors.Is(err, cipher.ErrDecrypt) {
			t.Errorf("Decrypt(%q): want ErrDecrypt, got %v", in, err)
		}
	}
	if _, err := cipher.OpenSSLEncrypt([]byte("x"), testKey, make([]byte, 15)); err == nil {
		t.Error("OpenSSLEncrypt accepted a 15-byte IV")
	}
}

func FuzzDecrypt(f *testing.F) {
	enc, _ := cipher.EncryptWithIV(testKey, serialize.String("x"), make([]byte, 16))
	f.Add(enc)
	f.Add("|")
	f.Add("YQ==|YWJjZGVmZ2hpamtsbW5vcA==")
	f.Fuzz(func(t *testing.T, s string) {
		v, err := cipher.Decrypt(testKey, s)
		if (v == nil) == (err == nil) {
			t.Fatalf("Decrypt(%q) = %v, %v", s, v, err)
		}
	})
}
