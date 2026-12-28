package seatify

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
)

func testStoredLicense() storedLicense {
	return storedLicense{
		Version:                 1,
		LicenseKey:              "ABCDE-FGHIJ-KLMNO-PQRST-UVWXY",
		User:                    &LicenseUser{ExternalRef: "user-42", Email: "anna@example.com", FirstName: "Anna", LastName: "Berg"},
		LatestSeenAt:            testNow.Add(250 * time.Millisecond),
		LicenseFile:             "-----BEGIN SEATIFY LICENSE FILE-----\nabc\n-----END SEATIFY LICENSE FILE-----\n",
		HeartbeatSeconds:        3600,
		ProcessHeartbeatSeconds: 300,
		Trial:                   true,
		unknownFields:           map[string]json.RawMessage{},
	}
}

func TestSavedLicenseIsLoadedAgain(t *testing.T) {
	maxDevices := 6
	expiresAt := testNow.Add(-day)
	refused := testStoredLicense()
	refused.Refusal = &storedRefusal{Reason: "new_reason", License: &refusedLicense{
		ID: "lic00000000000001", Name: "ATLAS Perpetual Desktop #0016", Status: StatusExpired, Expired: true, ExpiresAt: &expiresAt,
		Entitlements: []Entitlement{{Code: "API_ACCESS", Name: "API Access"}}, Limits: Limits{MaxDevices: &maxDevices}, VerifiedAt: testNow,
	}}
	refusedWithoutLicense := testStoredLicense()
	refusedWithoutLicense.Refusal = &storedRefusal{Reason: ReasonLicenseNotFound}

	for name, license := range map[string]storedLicense{
		"all fields":                  testStoredLicense(),
		"only the key":                {Version: 1, LicenseKey: "KEY", LatestSeenAt: testNow, unknownFields: map[string]json.RawMessage{}},
		"a refusal":                   refused,
		"a refusal without a license": refusedWithoutLicense,
	} {
		t.Run(name, func(t *testing.T) {
			store := licenseStore{values: fileStore{dir: t.TempDir(), productID: "prod_1"}}
			if err := store.save(license); err != nil {
				t.Fatal(err)
			}

			loaded, err := store.load()
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(*loaded, license) {
				t.Errorf("The license is %+v.", *loaded)
			}
		})
	}
}

func TestFieldOfANewerVersionIsKeptBySave(t *testing.T) {
	values := &memoryStore{value: []byte(`{"version":1,"license_key":"KEY","latest_seen_at":"2027-01-15T08:00:00Z","license_file":"FILE","newer_field":{"a":[1,2]}}`)}
	store := licenseStore{values: values}

	license, err := store.load()
	if err != nil {
		t.Fatal(err)
	}
	license.LicenseFile = ""
	license.Trial = true
	if err := store.save(*license); err != nil {
		t.Fatal(err)
	}

	var saved map[string]any
	if err := json.Unmarshal(values.value, &saved); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(saved["newer_field"], map[string]any{"a": []any{1.0, 2.0}}) || saved["trial"] != true {
		t.Errorf("The saved value is %v.", saved)
	}
	if _, found := saved["license_file"]; found {
		t.Error("The license file came back.")
	}
}

func TestStoredValueThatCannotBeReadIsAnError(t *testing.T) {
	for _, value := range []string{
		"", "null", "not json", `{"version":1,"license_key":"KEY"`, `{"license_key":"KEY"}`, `{"version":2,"license_key":"KEY"}`, `{"version":1}`,
	} {
		license, err := licenseStore{values: &memoryStore{value: append([]byte{}, value...)}}.load()
		if license != nil || !errors.Is(err, ErrStorageUnavailable) {
			t.Errorf("The value %q gives %+v and the error %v.", value, license, err)
		}
	}
}

func TestFileStoreWithoutAFileIsEmpty(t *testing.T) {
	store := fileStore{dir: filepath.Join(t.TempDir(), "missing"), productID: "prod_1"}

	if value, err := store.Load(); value != nil || err != nil {
		t.Errorf("The value is %q with the error %v.", value, err)
	}
	if err := store.Delete(); err != nil {
		t.Error(err)
	}
}

func TestFileStoreReplacesAndDeletesTheValue(t *testing.T) {
	dir := t.TempDir()
	store := fileStore{dir: dir, productID: "prod_1"}
	other := fileStore{dir: dir, productID: "prod_2"}
	for _, save := range []struct {
		store fileStore
		value string
	}{{store, "first, which is longer"}, {store, "second"}, {other, "other"}} {
		if err := save.store.Save([]byte(save.value)); err != nil {
			t.Fatal(err)
		}
	}

	if value, err := store.Load(); string(value) != "second" || err != nil {
		t.Errorf("The value is %q with the error %v.", value, err)
	}
	if files, _ := os.ReadDir(dir); len(files) != 2 {
		t.Errorf("The folder has %d files.", len(files))
	}

	if err := store.Delete(); err != nil {
		t.Fatal(err)
	}
	if value, err := store.Load(); value != nil || err != nil {
		t.Errorf("The value is %q with the error %v.", value, err)
	}
	if value, _ := other.Load(); string(value) != "other" {
		t.Errorf("The value of the other product is %q.", value)
	}
}

func TestFileStoreIsReadableOnlyByTheUser(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("The folder of the user has the access rules on Windows.")
	}

	dir := filepath.Join(t.TempDir(), "seatify")
	store := fileStore{dir: dir, productID: "prod_1"}
	if err := store.Save([]byte("value")); err != nil {
		t.Fatal(err)
	}

	path, _ := store.path()
	for file, expected := range map[string]fs.FileMode{dir: 0o700, path: 0o600} {
		info, err := os.Stat(file)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != expected {
			t.Errorf("The mode of %s is %v.", file, info.Mode())
		}
	}
}

func TestFileStoreStaysInItsFolder(t *testing.T) {
	path, err := fileStore{dir: "folder", productID: "../../other"}.path()
	if err != nil || filepath.Dir(path) != "folder" {
		t.Errorf("The path is %s with the error %v.", path, err)
	}
}

func TestFileStoreWithoutAUserFolderIsAnError(t *testing.T) {
	for _, name := range []string{"HOME", "XDG_CONFIG_HOME", "LocalAppData"} {
		t.Setenv(name, "")
	}
	store := fileStore{productID: "prod_1"}

	if _, err := store.Load(); err == nil {
		t.Error("The load has no error.")
	}
	if err := store.Save([]byte("value")); err == nil {
		t.Error("The save has no error.")
	}
	if err := store.Delete(); err == nil {
		t.Error("The delete has no error.")
	}
}

func TestSaveThatFailsKeepsTheValueAndLeavesNoOtherFile(t *testing.T) {
	dir := t.TempDir()
	store := fileStore{dir: dir, productID: "prod_1"}
	path, _ := store.path()
	// A file cannot replace a folder, so the last step of the save fails.
	if err := os.MkdirAll(filepath.Join(path, "child"), 0o700); err != nil {
		t.Fatal(err)
	}

	if err := store.Save([]byte("value")); err == nil {
		t.Error("The save has no error.")
	}

	if files, _ := os.ReadDir(dir); len(files) != 1 {
		t.Errorf("The folder has %d files.", len(files))
	}
}

const storeWriterDir = "SEATIFY_TEST_STORE_WRITER_DIR"

// This is the program of the next two tests. It saves long values until the test kills it.
func TestStoreWriterProcess(t *testing.T) {
	dir := os.Getenv(storeWriterDir)
	if dir == "" {
		t.Skip("Only another test starts this program.")
	}

	store := fileStore{dir: dir, productID: "prod_1"}
	for letter := 'a'; ; letter = 'a' + (letter-'a'+1)%26 {
		if err := store.Save([]byte(strings.Repeat(string(letter), 200_000))); err != nil {
			t.Fatal(err)
		}
	}
}

func startStoreWriter(t *testing.T, dir string) *exec.Cmd {
	t.Helper()

	writer := exec.Command(os.Args[0], "-test.run=^TestStoreWriterProcess$")
	writer.Env = append(os.Environ(), storeWriterDir+"="+dir)
	if err := writer.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = writer.Process.Kill()
		_ = writer.Wait()
	})

	return writer
}

func expectWholeValue(t *testing.T, store fileStore) bool {
	t.Helper()

	value, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	if value == nil {
		return false
	}
	if len(value) != 200_000 || strings.Trim(string(value), string(value[:1])) != "" {
		t.Fatalf("The value has %d bytes and is not whole.", len(value))
	}

	return true
}

func waitForValue(t *testing.T, store fileStore) {
	t.Helper()

	for deadline := time.Now().Add(20 * time.Second); !expectWholeValue(t, store); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("The other program saved no value.")
		}
	}
}

func TestCrashDuringAWriteKeepsAWholeValue(t *testing.T) {
	for run := range 10 {
		store := fileStore{dir: t.TempDir(), productID: "prod_1"}
		writer := startStoreWriter(t, store.dir)
		waitForValue(t, store)

		time.Sleep(time.Duration(run) * 3 * time.Millisecond)
		if err := writer.Process.Kill(); err != nil {
			t.Fatal(err)
		}
		_ = writer.Wait()

		if !expectWholeValue(t, store) {
			t.Fatal("The value is gone.")
		}
		if err := store.Save([]byte("after the crash")); err != nil {
			t.Fatal(err)
		}
	}
}

func TestTwoProgramsDoNotDamageTheFileOfEachOther(t *testing.T) {
	store := fileStore{dir: t.TempDir(), productID: "prod_1"}
	startStoreWriter(t, store.dir)
	startStoreWriter(t, store.dir)
	waitForValue(t, store)

	for deadline := time.Now().Add(time.Second); time.Now().Before(deadline); {
		if !expectWholeValue(t, store) {
			t.Fatal("The value is gone.")
		}
	}
	for range 50 {
		if err := store.Save([]byte(strings.Repeat("z", 200_000))); err != nil {
			t.Fatal(err)
		}
	}
}

func TestUptimeMovesForward(t *testing.T) {
	before := systemClock{}.uptime()
	time.Sleep(50 * time.Millisecond)

	if passed := (systemClock{}).uptime() - before; passed < 30*time.Millisecond || passed > 10*time.Second {
		t.Errorf("The uptime moved by %v.", passed)
	}
	if text := (systemClock{}).now().String(); strings.Contains(text, "m=") {
		t.Errorf("The time has a monotonic part: %s.", text)
	}
}
