//go:build linux

package updater

import (
	"net"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestLoggedInUIDsAreUsersWithASessionBus(t *testing.T) {
	run := t.TempDir()
	for _, uid := range []string{"0", "120", "1000", "1001", "1002", "gdm"} {
		if err := os.Mkdir(filepath.Join(run, uid), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, uid := range []string{"0", "120", "1000", "1002"} {
		l, err := net.Listen("unix", filepath.Join(run, uid, "bus"))
		if err != nil {
			t.Skipf("cannot make a unix socket: %v", err)
		}
		defer l.Close()
	}
	// 1001 has a plain file, not a socket: no running user manager.
	if err := os.WriteFile(filepath.Join(run, "1001", "bus"), nil, 0o644); err != nil {
		t.Fatal(err)
	}

	if got, want := loggedInUIDs(run), []string{"1000", "1002"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}
