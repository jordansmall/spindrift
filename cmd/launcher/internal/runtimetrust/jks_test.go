package runtimetrust

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha1"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/binary"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func testCertPEM(t *testing.T, cn string) (der []byte, pemBytes []byte) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: cn},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign,
	}
	der, err = x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return der, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
}

// readJKS parses a JKS the way the JDK does and returns each trusted-cert
// entry's DER, failing on any malformed field or a bad digest.
func readJKS(t *testing.T, data []byte) [][]byte {
	t.Helper()
	if len(data) < 12+20 {
		t.Fatalf("JKS is %d bytes", len(data))
	}
	body, digest := data[:len(data)-20], data[len(data)-20:]
	sum := sha1.Sum(append([]byte("Mighty Aphrodite"), body...))
	if !bytes.Equal(sum[:], digest) {
		t.Errorf("digest %x, want %x", digest, sum)
	}
	r := bytes.NewReader(body)
	u32 := func() uint32 {
		var v uint32
		if err := binary.Read(r, binary.BigEndian, &v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	utf := func() string {
		var n uint16
		if err := binary.Read(r, binary.BigEndian, &n); err != nil {
			t.Fatal(err)
		}
		b := make([]byte, n)
		if _, err := r.Read(b); err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	if m := u32(); m != 0xFEEDFEED {
		t.Fatalf("magic %x", m)
	}
	if v := u32(); v != 2 {
		t.Fatalf("version %d", v)
	}
	n := u32()
	var ders [][]byte
	aliases := map[string]bool{}
	for i := uint32(0); i < n; i++ {
		if tag := u32(); tag != 2 {
			t.Fatalf("entry %d tag %d, want 2", i, tag)
		}
		alias := utf()
		if aliases[alias] {
			t.Errorf("alias %q repeated", alias)
		}
		aliases[alias] = true
		var ts uint64
		if err := binary.Read(r, binary.BigEndian, &ts); err != nil {
			t.Fatal(err)
		}
		if typ := utf(); typ != "X.509" {
			t.Fatalf("entry %d type %q", i, typ)
		}
		der := make([]byte, u32())
		if _, err := r.Read(der); err != nil {
			t.Fatal(err)
		}
		ders = append(ders, der)
	}
	if r.Len() != 0 {
		t.Errorf("%d trailing bytes before the digest", r.Len())
	}
	return ders
}

func TestJKS_OneTrustedEntryPerCertificateBlock(t *testing.T) {
	var bundle []byte
	var want [][]byte
	for _, cn := range []string{"public root", "another root", "box CA"} {
		der, p := testCertPEM(t, cn)
		want = append(want, der)
		bundle = append(bundle, p...)
	}
	out, err := JKS(bundle)
	if err != nil {
		t.Fatal(err)
	}
	got := readJKS(t, out)
	if len(got) != len(want) {
		t.Fatalf("%d entries, want %d", len(got), len(want))
	}
	for i := range want {
		if !bytes.Equal(got[i], want[i]) {
			t.Errorf("entry %d is not the bundle's certificate %d", i, i)
		}
	}
}

func TestJKS_NoCertificateIsAnError(t *testing.T) {
	for name, bundle := range map[string]string{
		"empty":    "",
		"not PEM":  "hello",
		"key only": string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: []byte{1}})),
	} {
		if _, err := JKS([]byte(bundle)); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
}

func TestApply_JVMRowWritesATruststoreFromTheBundle(t *testing.T) {
	der, p := testCertPEM(t, "box CA")
	dir := t.TempDir()
	bundle := filepath.Join(dir, "bundle.crt")
	if err := os.WriteFile(bundle, p, 0o600); err != nil {
		t.Fatal(err)
	}
	jvm, ok := Lookup(JVM)
	if !ok {
		t.Fatal("no JVM row")
	}
	env := map[string]string{}
	err := Apply([]Runtime{jvm}, bundle, dir, noEnv, func(k, v string) error { env[k] = v; return nil })
	if err != nil {
		t.Fatal(err)
	}
	store := filepath.Join(dir, "truststore.jks")
	opts := env["JAVA_TOOL_OPTIONS"]
	for _, want := range []string{"-Djavax.net.ssl.trustStore=" + store, "-Djavax.net.ssl.trustStoreType=JKS"} {
		if !strings.Contains(opts, want) {
			t.Errorf("JAVA_TOOL_OPTIONS = %q, want it to contain %q", opts, want)
		}
	}
	data, err := os.ReadFile(store)
	if err != nil {
		t.Fatal(err)
	}
	ders := readJKS(t, data)
	if len(ders) != 1 || !bytes.Equal(ders[0], der) {
		t.Errorf("truststore entries = %d, want the Box CA alone", len(ders))
	}
}

func TestApply_PointsEveryVariableAtTheBundle(t *testing.T) {
	env := map[string]string{}
	rows := []Runtime{{Name: "a", Vars: []string{"X", "Y"}}}
	if err := Apply(rows, "/b", t.TempDir(), noEnv, func(k, v string) error { env[k] = v; return nil }); err != nil {
		t.Fatal(err)
	}
	if env["X"] != "/b" || env["Y"] != "/b" {
		t.Errorf("env = %v", env)
	}
}

func TestApply_MissingBundleNamesTheJVMRow(t *testing.T) {
	jvm, _ := Lookup(JVM)
	err := Apply([]Runtime{jvm}, filepath.Join(t.TempDir(), "absent"), t.TempDir(), noEnv, func(string, string) error { return nil })
	if err == nil || !strings.Contains(err.Error(), "JVM") {
		t.Errorf("err = %v, want it to name the JVM row", err)
	}
}

func noEnv(string) string { return "" }

func TestApply_JVMAppendsToOperatorJavaToolOptions(t *testing.T) {
	jvm, _ := Lookup(JVM)
	for _, c := range []struct{ prior, want string }{
		{"-Xmx1g", "-Xmx1g "},
		{"", ""},
	} {
		dir := t.TempDir()
		bundle := filepath.Join(dir, "bundle.crt")
		p := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: []byte("der")})
		if err := os.WriteFile(bundle, p, 0o600); err != nil {
			t.Fatal(err)
		}
		env := map[string]string{}
		getenv := func(k string) string {
			if k == "JAVA_TOOL_OPTIONS" {
				return c.prior
			}
			return ""
		}
		if err := Apply([]Runtime{jvm}, bundle, dir, getenv, func(k, v string) error { env[k] = v; return nil }); err != nil {
			t.Fatal(err)
		}
		want := c.want + "-Djavax.net.ssl.trustStore=" + filepath.Join(dir, "truststore.jks") + " -Djavax.net.ssl.trustStoreType=JKS"
		if got := env["JAVA_TOOL_OPTIONS"]; got != want {
			t.Errorf("prior %q: JAVA_TOOL_OPTIONS = %q, want %q", c.prior, got, want)
		}
	}
}

func TestApply_PlainVarsOverwriteAPriorValue(t *testing.T) {
	env := map[string]string{}
	rows := []Runtime{{Name: "a", Vars: []string{"X"}}}
	prior := func(string) string { return "old" }
	if err := Apply(rows, "/b", t.TempDir(), prior, func(k, v string) error { env[k] = v; return nil }); err != nil {
		t.Fatal(err)
	}
	if env["X"] != "/b" {
		t.Errorf("X = %q, want /b", env["X"])
	}
}
