package serverauth

import (
	"crypto/ed25519"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// keyName is the file name the tests use; the real path comes from
// internal/servconf's KeyPath.
const keyName = "server.key"

func TestServerKeyRoundTrip(t *testing.T) {
	_, key, err := GenerateServerKey()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), keyName)
	if err := SaveServerKey(path, key); err != nil {
		t.Fatal(err)
	}
	got, err := LoadServerKey(path)
	if err != nil {
		t.Fatal(err)
	}
	if !key.Equal(got) {
		t.Fatal("the key that came back is not the key that was saved")
	}
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && st.Mode().Perm() != ServerKeyMode {
		t.Fatalf("key file mode = %04o, want %04o", st.Mode().Perm(), ServerKeyMode)
	}
	// No temporary file may be left behind.
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != keyName {
		names := make([]string, 0, len(entries))
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Fatalf("directory holds %v, want just %s", names, keyName)
	}
}

func TestLoadServerKeyRefusesALooseFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows does not carry POSIX permission bits")
	}
	_, key, err := GenerateServerKey()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), keyName)
	if err := SaveServerKey(path, key); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadServerKey(path); err == nil {
		t.Fatal("a 0644 key file was accepted; it must be refused")
	} else if !strings.Contains(err.Error(), "0600") {
		t.Fatalf("error = %v, want it to mention 0600", err)
	}
}

func TestLoadServerKeyRefuses0400(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows does not carry POSIX permission bits")
	}
	_, key, err := GenerateServerKey()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), keyName)
	if err := SaveServerKey(path, key); err != nil {
		t.Fatal(err)
	}
	// 0400 was accepted before; the rule is exactly 0600, the same as
	// internal/servconf's CheckKeyPerm.
	if err := os.Chmod(path, 0o400); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadServerKey(path); err == nil {
		t.Fatal("a 0400 key file was accepted; the mode must be exactly 0600")
	}
	t.Cleanup(func() { _ = os.Chmod(path, 0o600) })
}

func TestLoadOrGenerateServerKey(t *testing.T) {
	path := filepath.Join(t.TempDir(), keyName)
	first, load, created, err := LoadOrGenerateServerKey(path)
	if err != nil || !created {
		t.Fatalf("first call: created=%v err=%v", created, err)
	}
	if runtime.GOOS == "windows" && load.Warning == "" {
		t.Error("first call on Windows gave no permission Warning")
	}
	second, load2, created, err := LoadOrGenerateServerKey(path)
	if err != nil || created {
		t.Fatalf("second call: created=%v err=%v", created, err)
	}
	if runtime.GOOS == "windows" && load2.Warning == "" {
		t.Error("second call on Windows gave no permission Warning")
	}
	if !first.Equal(second) {
		t.Fatal("the second call generated a different key")
	}
}

func TestIdentityPinIsStableAcrossCertificates(t *testing.T) {
	_, key, err := GenerateServerKey()
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC)
	a, err := NewIdentity(key, "server-a", now)
	if err != nil {
		t.Fatal(err)
	}
	b, err := NewIdentity(key, "server-b", now.Add(48*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if a.Cert.SerialNumber.Cmp(b.Cert.SerialNumber) == 0 {
		t.Fatal("the two certificates got the same serial; the test proves nothing")
	}
	if a.Fingerprint() != b.Fingerprint() {
		t.Fatalf("pin changed with the certificate: %s vs %s", a.Fingerprint(), b.Fingerprint())
	}
	if a.Pin() != b.Pin() {
		t.Fatal("raw pin changed with the certificate")
	}
	if !strings.HasPrefix(a.Fingerprint(), "SHA256:") {
		t.Fatalf("fingerprint %q is not in the SHA256: form", a.Fingerprint())
	}
	// The pin of the key itself, with no certificate at all, is the same pin.
	fromKey, err := FingerprintOfKey(key.Public().(ed25519.PublicKey))
	if err != nil {
		t.Fatal(err)
	}
	if fromKey != a.Fingerprint() {
		t.Fatalf("FingerprintOfKey = %s, cert pin = %s", fromKey, a.Fingerprint())
	}
	// And so is the pin of the DER bytes on the wire.
	fromDER, err := FingerprintOfDER(a.DER)
	if err != nil {
		t.Fatal(err)
	}
	if fromDER != a.Fingerprint() {
		t.Fatalf("FingerprintOfDER = %s, want %s", fromDER, a.Fingerprint())
	}
}

func TestPinStringRoundTrip(t *testing.T) {
	_, key, err := GenerateServerKey()
	if err != nil {
		t.Fatal(err)
	}
	id, err := NewIdentity(key, "srv", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	back, err := ParsePin(id.Fingerprint())
	if err != nil {
		t.Fatal(err)
	}
	if back != id.Pin() {
		t.Fatal("ParsePin did not return the pin FormatPin wrote")
	}
	for _, bad := range []string{"", "sha256:abc", "SHA256:", "SHA256:!!not base64!!", "SHA256:AAAA"} {
		if _, err := ParsePin(bad); err == nil {
			t.Errorf("ParsePin(%q) accepted a malformed pin", bad)
		}
	}
}

func TestSelfSignedCertIsSelfSigned(t *testing.T) {
	_, key, err := GenerateServerKey()
	if err != nil {
		t.Fatal(err)
	}
	id, err := NewIdentity(key, "srv", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	c := id.Cert
	if err := c.CheckSignature(c.SignatureAlgorithm, c.RawTBSCertificate, c.Signature); err != nil {
		t.Fatalf("certificate does not verify under its own key: %v", err)
	}
	if err := c.CheckSignatureFrom(c); err == nil {
		t.Log("note: certificate is also a CA (unexpected but harmless for pinning)")
	}
	if _, _, err := SelfSignedCert(ed25519.PrivateKey(nil), "srv", time.Now()); err == nil {
		t.Fatal("SelfSignedCert accepted an empty key")
	}
}

func TestLoadServerKeyCheckedReportsPermissionTrust(t *testing.T) {
	_, key, err := GenerateServerKey()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), keyName)
	if err := SaveServerKey(path, key); err != nil {
		t.Fatal(err)
	}
	got, info, err := LoadServerKeyChecked(path)
	if err != nil {
		t.Fatal(err)
	}
	if !key.Equal(got) {
		t.Fatal("LoadServerKeyChecked returned a different key")
	}
	if runtime.GOOS == "windows" {
		// Windows cannot express 0600 in os.FileMode: the key is trusted and
		// the caller is warned, the same rule internal/servconf applies.
		if info.PermChecked {
			t.Error("Windows reported the mode as verified")
		}
		if info.Warning == "" {
			t.Fatal("no Warning on Windows: the caller cannot tell the mode was not verified")
		}
	} else {
		if !info.PermChecked {
			t.Error("POSIX did not verify the mode")
		}
		if info.Warning != "" {
			t.Errorf("unexpected Warning on POSIX: %q", info.Warning)
		}
	}
}
