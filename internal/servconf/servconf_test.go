package servconf

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
)

func utc(s string) *time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	u := t.UTC()
	return &u
}

// sampleServer is a file with every field filled, including a revoked device.
func sampleServer() *Server {
	created := time.Date(2027, 2, 1, 10, 0, 0, 0, time.UTC)
	return &Server{
		Schema:            SchemaVersion,
		ServerID:          "srv-9f1a2b3c4d5e6f70",
		CreatedAt:         created,
		ServerVersion:     "0.4.0",
		AllowRemoteUnlock: true,
		Devices: []Device{
			{
				ID:      "dev-7f3a",
				Name:    "alice-laptop",
				Kind:    "desktop",
				PubKey:  "ed25519:AAAA",
				Caps:    []string{"read", "exec", "approve"},
				Created: created.Add(time.Hour),
			},
			{
				ID:      "dev-0001",
				Name:    "mcp@alice-laptop",
				Kind:    "mcp",
				PubKey:  "ed25519:BBBB",
				Caps:    []string{"read", "exec"},
				Created: created.Add(2 * time.Hour),
				Revoked: true,
			},
		},
	}
}

func mustSaveServer(t *testing.T, dir string, s *Server) {
	t.Helper()
	if err := SaveServer(dir, s); err != nil {
		t.Fatalf("SaveServer: %v", err)
	}
}

func TestNewServer(t *testing.T) {
	a, err := NewServer("0.4.0")
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	if a.Schema != SchemaVersion {
		t.Fatalf("schema = %d, want %d", a.Schema, SchemaVersion)
	}
	if !strings.HasPrefix(a.ServerID, "srv-") || len(a.ServerID) != 4+16 {
		t.Fatalf("server id = %q, want srv- and 16 hex chars", a.ServerID)
	}
	if a.AllowRemoteUnlock {
		t.Fatal("remote unlock must default to off")
	}
	if len(a.Devices) != 0 {
		t.Fatalf("devices = %v, want none", a.Devices)
	}
	if a.CreatedAt.IsZero() || a.CreatedAt.Location() != time.UTC {
		t.Fatalf("created_at = %v, want a UTC time", a.CreatedAt)
	}
	if a.ServerVersion != "0.4.0" {
		t.Fatalf("server_version = %q", a.ServerVersion)
	}
	b, err := NewServer("0.4.0")
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	if a.ServerID == b.ServerID {
		t.Fatalf("two servers got the same id %q", a.ServerID)
	}
}

func TestServerRoundTrip(t *testing.T) {
	dir := t.TempDir()
	want := sampleServer()
	mustSaveServer(t, dir, want)

	got, err := LoadServer(dir)
	if err != nil {
		t.Fatalf("LoadServer: %v", err)
	}
	if !got.Exists {
		t.Fatal("Exists = false after SaveServer")
	}
	if got.Server == nil {
		t.Fatal("Server = nil after SaveServer")
	}
	if !reflect.DeepEqual(got.Server, want) {
		t.Fatalf("round trip changed the file:\n got %+v\nwant %+v", *got.Server, *want)
	}
	if err := CheckSchema(got.Server); err != nil {
		t.Fatalf("CheckSchema on a file we just wrote: %v", err)
	}
	if len(got.TrustedDevices()) != 2 {
		t.Fatalf("TrustedDevices = %d, want 2", len(got.TrustedDevices()))
	}
}

func TestLoadServerMissingIsFirstStart(t *testing.T) {
	dir := t.TempDir()
	got, err := LoadServer(dir)
	if err != nil {
		t.Fatalf("missing server.json must not be an error, got %v", err)
	}
	if got.Exists || got.Server != nil || got.PermOK || got.Warning != "" {
		t.Fatalf("missing file yielded %+v, want a zero ServerLoad", got)
	}
	if got.RemoteUnlockAllowed() || got.TrustedDevices() != nil {
		t.Fatal("a missing file must not allow remote unlock or yield devices")
	}
	// The file must not have been created by reading it.
	if _, err := os.Stat(ServerPath(dir)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("LoadServer created %s (stat err %v)", ServerPath(dir), err)
	}
}

func TestLoadServerCorruptIsAnError(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(ServerPath(dir), []byte("{ not json"), FileMode); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadServer(dir); err == nil {
		t.Fatal("a corrupt server.json must return an error so the caller refuses to start")
	}
}

func TestTrustPerms(t *testing.T) {
	cases := []struct {
		name    string
		mode    os.FileMode
		goos    string
		ok      bool
		wantWrn bool
	}{
		{"posix 0600 is trusted", 0o600, "linux", true, false},
		{"posix 0644 is not", 0o644, "linux", false, true},
		{"posix 0660 is not", 0o660, "linux", false, true},
		{"posix 0400 is not", 0o400, "linux", false, true},
		{"posix 0777 is not", 0o777, "linux", false, true},
		{"darwin follows the same rule", 0o644, "darwin", false, true},
		{"windows cannot tell, trusts and warns", 0o600, "windows", true, true},
		{"windows 0666 trusts and warns", 0o666, "windows", true, true},
		{"windows 0444 trusts and warns", 0o444, "windows", true, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ok, warning := trustPerms(c.mode, c.goos)
			if ok != c.ok {
				t.Fatalf("ok = %v, want %v", ok, c.ok)
			}
			if (warning != "") != c.wantWrn {
				t.Fatalf("warning = %q, want non-empty=%v", warning, c.wantWrn)
			}
		})
	}
}

// chmodNon0600 makes the file's mode something other than 0600 and reports
// whether the platform let it happen (on filesystems that cannot, the test is
// skipped rather than faked).
func chmodNon0600(t *testing.T, path string) {
	t.Helper()
	if err := os.Chmod(path, 0o644); err != nil {
		t.Skipf("cannot chmod %s: %v", path, err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if perm0600(info.Mode()) {
		t.Skipf("this platform still reports %#o after chmod 0644", info.Mode().Perm())
	}
}

// TestLoadServerUntrustedSecurityFields drives the POSIX rule directly, so it
// runs on Windows too: the caller passes the platform in.
func TestLoadServerUntrustedSecurityFields(t *testing.T) {
	dir := t.TempDir()
	mustSaveServer(t, dir, sampleServer())

	chmodNon0600(t, ServerPath(dir))
	t.Cleanup(func() { _ = os.Chmod(ServerPath(dir), FileMode) })

	got, err := loadServerFor(dir, "linux")
	if err != nil {
		t.Fatalf("loadServerFor(linux): %v", err)
	}
	if !got.Exists {
		t.Fatal("Exists = false")
	}
	if got.PermOK {
		t.Fatal("PermOK = true for a file that is not 0600")
	}
	if got.Warning == "" {
		t.Fatal("a wrong mode must produce a warning the caller can log")
	}
	if got.Server.AllowRemoteUnlock {
		t.Fatal("allow_remote_unlock must be read as false when the mode is untrusted")
	}
	if len(got.Server.Devices) != 0 {
		t.Fatalf("devices must be empty when the mode is untrusted, got %d", len(got.Server.Devices))
	}
	if got.RemoteUnlockAllowed() {
		t.Fatal("RemoteUnlockAllowed = true on an untrusted file")
	}
	if got.TrustedDevices() != nil {
		t.Fatal("TrustedDevices must yield nothing on an untrusted file")
	}
	// The identity itself is not a security decision: it stays readable.
	if got.Server.ServerID != "srv-9f1a2b3c4d5e6f70" || got.Server.Schema != SchemaVersion {
		t.Fatalf("identity was lost: %+v", *got.Server)
	}
}

func TestLoadServerWindowsRuleTrustsWithWarning(t *testing.T) {
	dir := t.TempDir()
	mustSaveServer(t, dir, sampleServer())

	got, err := loadServerFor(dir, "windows")
	if err != nil {
		t.Fatalf("loadServerFor(windows): %v", err)
	}
	if !got.PermOK {
		t.Fatal("PermOK = false on windows, where the mode cannot express the rule")
	}
	if !strings.Contains(got.Warning, "windows") {
		t.Fatalf("warning = %q, want it to name the platform", got.Warning)
	}
	if !got.Server.AllowRemoteUnlock || len(got.Server.Devices) != 2 {
		t.Fatalf("windows must trust the security fields, got unlock=%v devices=%d",
			got.Server.AllowRemoteUnlock, len(got.Server.Devices))
	}
}

func TestLoadServerPOSIXTrustedWhen0600(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("windows cannot report 0600 in os.FileMode")
	}
	dir := t.TempDir()
	mustSaveServer(t, dir, sampleServer())
	info, err := os.Stat(ServerPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	if !perm0600(info.Mode()) {
		t.Fatalf("SaveServer wrote mode %#o, want 0600", info.Mode().Perm())
	}
	got, err := LoadServer(dir)
	if err != nil {
		t.Fatalf("LoadServer: %v", err)
	}
	if !got.PermOK || got.Warning != "" {
		t.Fatalf("PermOK = %v warning = %q on a 0600 file", got.PermOK, got.Warning)
	}
	if !got.RemoteUnlockAllowed() {
		t.Fatal("RemoteUnlockAllowed = false on a trusted file with the switch on")
	}
}

func TestSaveServerLeavesNoTempFile(t *testing.T) {
	dir := t.TempDir()
	mustSaveServer(t, dir, sampleServer())
	mustSaveServer(t, dir, sampleServer()) // a second save replaces the first
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tmp") {
			t.Fatalf("leftover temp file %q after a successful save", e.Name())
		}
	}
	if len(entries) != 1 || entries[0].Name() != ServerFileName {
		t.Fatalf("dir holds %v, want just %s", entries, ServerFileName)
	}
}

// TestSaveServerFailureKeepsTheOldFile is the atomicity promise: a failed save
// must not truncate or half-write the file the server is running on.
func TestSaveServerFailureKeepsTheOldFile(t *testing.T) {
	dir := t.TempDir()
	old := sampleServer()
	mustSaveServer(t, dir, old)

	// Block the temp path with a directory so the write cannot happen.
	blocker := ServerPath(dir) + ".tmp"
	if err := os.Mkdir(blocker, 0o700); err != nil {
		t.Fatalf("could not create the blocker: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(blocker) })

	next := sampleServer()
	next.ServerID = "srv-different"
	if err := SaveServer(dir, next); err == nil {
		t.Fatal("SaveServer succeeded although the temp path was unusable")
	}

	got, err := LoadServer(dir)
	if err != nil {
		t.Fatalf("LoadServer after a failed save: %v", err)
	}
	if got.Server == nil || got.Server.ServerID != old.ServerID {
		t.Fatalf("the old file did not survive a failed save: %+v", got.Server)
	}
}

func TestSaveServerFailsWhenDirCannotBeCreated(t *testing.T) {
	dir := t.TempDir()
	blocker := filepath.Join(dir, "not-a-dir")
	if err := os.WriteFile(blocker, []byte("x"), FileMode); err != nil {
		t.Fatal(err)
	}
	// The data directory is a regular file: SaveServer must fail (and the
	// caller must refuse to start on this error).
	if err := SaveServer(blocker, sampleServer()); err == nil {
		t.Fatal("SaveServer into a regular file succeeded")
	}
}

func TestSaveServerNilIsAnError(t *testing.T) {
	if err := SaveServer(t.TempDir(), nil); err == nil {
		t.Fatal("SaveServer(nil) must be an error")
	}
}

func TestCheckSchema(t *testing.T) {
	cases := []struct {
		name   string
		server *Server
		want   error
	}{
		{"current schema", &Server{Schema: SchemaVersion}, nil},
		{"newer schema is refused", &Server{Schema: SchemaVersion + 1}, ErrSchemaTooNew},
		{"zero schema is refused", &Server{}, ErrSchemaUnknown},
		{"negative schema is refused", &Server{Schema: -1}, ErrSchemaUnknown},
		{"nil is refused", nil, ErrSchemaUnknown},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := CheckSchema(c.server)
			if c.want == nil {
				if err != nil {
					t.Fatalf("CheckSchema = %v, want nil", err)
				}
				return
			}
			if !errors.Is(err, c.want) {
				t.Fatalf("CheckSchema = %v, want it to wrap %v", err, c.want)
			}
		})
	}
}

// TestLoadServerRefusesAnUnreadableSchema is the belt to CheckSchema's braces:
// a file written by a newer server (or one with no schema at all) must fail
// the load itself, so a caller that never calls CheckSchema still refuses to
// start instead of reading a layout it does not understand.
func TestLoadServerRefusesAnUnreadableSchema(t *testing.T) {
	dir := t.TempDir()
	future := sampleServer()
	future.Schema = SchemaVersion + 1
	mustSaveServer(t, dir, future)
	if _, err := LoadServer(dir); !errors.Is(err, ErrSchemaTooNew) {
		t.Fatalf("LoadServer on a newer schema = %v, want ErrSchemaTooNew", err)
	}

	// A file with no schema number has no basis for being read either.
	if err := os.WriteFile(ServerPath(dir), []byte(`{"server_id":"srv-x"}`), FileMode); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadServer(dir); !errors.Is(err, ErrSchemaUnknown) {
		t.Fatalf("LoadServer on a schema-less file = %v, want ErrSchemaUnknown", err)
	}
}

func sampleState() State {
	return State{
		Devices: map[string]DeviceState{
			"dev-7f3a": {
				LastSeen:          utc("2027-02-02T10:00:00Z"),
				LastAddr:          "10.0.0.7",
				UnlockFailCount:   2,
				UnlockLockedUntil: utc("2027-02-02T10:05:00Z"),
			},
			"dev-0001": {},
		},
		UnlockGlobal: UnlockGlobal{
			FailCount:   3,
			LockedUntil: utc("2027-02-02T10:06:00Z"),
		},
	}
}

func TestStateRoundTrip(t *testing.T) {
	dir := t.TempDir()
	want := sampleState()
	if err := SaveState(dir, want); err != nil {
		t.Fatalf("SaveState: %v", err)
	}
	got, err := LoadState(dir)
	if err != nil {
		t.Fatalf("LoadState: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("round trip changed the state:\n got %+v\nwant %+v", got, want)
	}
	if d := got.Device("dev-7f3a"); d.UnlockFailCount != 2 || d.LastAddr != "10.0.0.7" {
		t.Fatalf("Device(dev-7f3a) = %+v", d)
	}
	if d := got.Device("nope"); !reflect.DeepEqual(d, DeviceState{}) {
		t.Fatalf("unknown device = %+v, want zero value", d)
	}
}

func TestStateMissingIsEmptyAndNotAnError(t *testing.T) {
	dir := t.TempDir()
	got, err := LoadState(dir)
	if err != nil {
		t.Fatalf("a missing state file must not be an error, got %v", err)
	}
	if !reflect.DeepEqual(got, State{}) {
		t.Fatalf("missing state = %+v, want the zero State", got)
	}
	// Deleting the file must not resurrect an old lock: the zero State has no
	// counters and no lockout deadline.
	if got.UnlockGlobal.FailCount != 0 || got.UnlockGlobal.LockedUntil != nil {
		t.Fatalf("a missing file yielded a lock: %+v", got.UnlockGlobal)
	}
}

func TestStateCorruptIsInformational(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(StatePath(dir), []byte("not json at all"), FileMode); err != nil {
		t.Fatal(err)
	}
	got, err := LoadState(dir)
	if !errors.Is(err, ErrCorrupt) {
		t.Fatalf("LoadState error = %v, want it to wrap ErrCorrupt", err)
	}
	if !reflect.DeepEqual(got, State{}) {
		t.Fatalf("a corrupt file must still yield the zero State, got %+v", got)
	}
}

func TestStateStringLeavesOutTheAddress(t *testing.T) {
	st := sampleState()
	for _, verb := range []string{"%v", "%+v", "%s"} {
		out := fmt.Sprintf(verb, st)
		if strings.Contains(out, "10.0.0.7") {
			t.Fatalf("%s printed last_addr: %s", verb, out)
		}
		if !strings.Contains(out, "dev-7f3a") {
			t.Fatalf("%s lost the device id: %s", verb, out)
		}
	}
	if out := fmt.Sprintf("%v", st.Device("dev-7f3a")); strings.Contains(out, "10.0.0.7") {
		t.Fatalf("DeviceState %%v printed last_addr: %s", out)
	}
}

func TestSaveStateLeavesNoTempFileAndIs0600(t *testing.T) {
	dir := t.TempDir()
	if err := SaveState(dir, sampleState()); err != nil {
		t.Fatalf("SaveState: %v", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tmp") {
			t.Fatalf("leftover temp file %q after a successful save", e.Name())
		}
	}
	if len(entries) != 1 || entries[0].Name() != StateFileName {
		t.Fatalf("dir holds %v, want just %s", entries, StateFileName)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(StatePath(dir))
		if err != nil {
			t.Fatal(err)
		}
		if !perm0600(info.Mode()) {
			t.Fatalf("SaveState wrote mode %#o, want 0600", info.Mode().Perm())
		}
	}
}

func TestSaveStateFailureKeepsTheOldFile(t *testing.T) {
	dir := t.TempDir()
	old := sampleState()
	if err := SaveState(dir, old); err != nil {
		t.Fatalf("SaveState: %v", err)
	}
	blocker := StatePath(dir) + ".tmp"
	if err := os.Mkdir(blocker, 0o700); err != nil {
		t.Fatalf("could not create the blocker: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(blocker) })

	next := State{UnlockGlobal: UnlockGlobal{FailCount: 9}}
	if err := SaveState(dir, next); err == nil {
		t.Fatal("SaveState succeeded although the temp path was unusable")
	}
	got, err := LoadState(dir)
	if err != nil {
		t.Fatalf("LoadState after a failed save: %v", err)
	}
	if !reflect.DeepEqual(got, old) {
		t.Fatalf("the old state did not survive a failed save: %+v", got)
	}
}

func TestSaveStateFailsWhenDirCannotBeCreated(t *testing.T) {
	dir := t.TempDir()
	blocker := filepath.Join(dir, "not-a-dir")
	if err := os.WriteFile(blocker, []byte("x"), FileMode); err != nil {
		t.Fatal(err)
	}
	if err := SaveState(blocker, sampleState()); err == nil {
		t.Fatal("SaveState into a regular file succeeded")
	}
}

func TestCheckKeyPerm(t *testing.T) {
	dir := t.TempDir()
	// No key yet: nothing to protect, not an error.
	if err := CheckKeyPerm(dir); err != nil {
		t.Fatalf("missing key file: %v", err)
	}
	key := KeyPath(dir)
	if err := os.WriteFile(key, []byte("key material"), FileMode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(key, FileMode); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if err := CheckKeyPerm(dir); err != nil {
			t.Fatalf("0600 key file: %v", err)
		}
		chmodNon0600(t, key)
		t.Cleanup(func() { _ = os.Chmod(key, FileMode) })
		err := CheckKeyPerm(dir)
		if !errors.Is(err, ErrKeyPerm) {
			t.Fatalf("CheckKeyPerm on a loose key = %v, want ErrKeyPerm", err)
		}
		return
	}
	// Windows: the mode cannot express the rule, so the check must not fail
	// for a reason it cannot actually see.
	if err := CheckKeyPerm(dir); err != nil {
		t.Fatalf("windows key check: %v", err)
	}
}

func TestKeyPathIsInsideTheDataDir(t *testing.T) {
	dir := t.TempDir()
	if got, want := KeyPath(dir), filepath.Join(dir, KeyFileName); got != want {
		t.Fatalf("KeyPath = %q, want %q", got, want)
	}
	if KeyFileName != "server.key" {
		t.Fatalf("KeyFileName = %q, want server.key", KeyFileName)
	}
}
