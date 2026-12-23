package update

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func oldCopy(t *testing.T, dir string) {
	t.Helper()
	if err := os.Mkdir(filepath.Join(dir, "capture"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		if name == "START HERE.txt" { // The smaller Windows ZIP omits this.
			continue
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte("old "+name), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "unrelated.mp4"), []byte("recording"), 0600); err != nil {
		t.Fatal(err)
	}
}

func assertCopy(t *testing.T, dir string, updated bool) {
	t.Helper()
	for _, name := range names {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if !updated && name == "START HERE.txt" && os.IsNotExist(err) {
			continue
		}
		prefix := "old "
		if updated {
			prefix = "new "
		}
		if err != nil || string(data) != prefix+name {
			t.Fatalf("wrong file %s: %q, %v", name, data, err)
		}
	}
	if got, err := os.ReadFile(filepath.Join(dir, "unrelated.mp4")); err != nil || string(got) != "recording" {
		t.Fatal("unrelated file modified", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range entries {
		if strings.HasPrefix(item.Name(), ".gspot-") && item.Name() != pending {
			left, err := os.ReadDir(filepath.Join(dir, item.Name()))
			t.Fatal("temporary update files left behind", item.Name(), left, err)
		}
	}
}

func TestDownloadThenInstallOnNextLaunch(t *testing.T) {
	data, pub := signedZip(t, "v0.2.10")
	c := newClient(t, pub)
	oldCopy(t, c.dir)
	feed(t, c, releaseJSON("v0.2.10", data), data)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	c.Run(ctx)
	assertCopy(t, c.dir, false)
	if c.Status().State != "ready" {
		t.Fatal(c.Status())
	}
	boot, err := New(filepath.Join(c.dir, "GSpot.exe"), "v0.2.9")
	if err != nil {
		t.Fatal(err)
	}
	boot.publicKey = pub
	launches := 0
	exit, err := boot.ApplyPending(func() error {
		launches++
		if _, err := os.Stat(filepath.Join(c.dir, pending)); !os.IsNotExist(err) {
			t.Fatal("update could loop on relaunch")
		}
		return nil
	})
	if !exit || err != nil || launches != 1 {
		t.Fatal(exit, err, launches, boot.Status())
	}
	if exit, err := boot.ApplyPending(nil); err != nil || exit {
		t.Fatal("applied twice", exit, err)
	}
	assertCopy(t, c.dir, true)
}

func TestCorruptCacheDoesNotPreventFreshDownload(t *testing.T) {
	data, pub := signedZip(t, "v0.2.10")
	c := newClient(t, pub)
	oldCopy(t, c.dir)
	if err := stage(c.dir, []byte("damaged")); err != nil {
		t.Fatal(err)
	}
	if exit, err := c.ApplyPending(nil); exit || err == nil || c.Status().State != "invalid" {
		t.Fatal("unverified local file was accepted")
	}
	feed(t, c, releaseJSON("v0.2.10", data), data)
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	c.Run(ctx)
	if c.Status().State != "ready" {
		t.Fatal("damaged cache prevented automatic recovery", c.Status())
	}
	assertCopy(t, c.dir, false)
}

func TestRejectStagedTamperingAndDowngrade(t *testing.T) {
	for _, tag := range []string{"v0.2.8", "v0.2.9", "v0.2.10"} {
		data, pub := signedZip(t, tag)
		c := newClient(t, pub)
		oldCopy(t, c.dir)
		if tag == "v0.2.10" {
			data[len(data)-6] ^= 1
		}
		if err := stage(c.dir, data); err != nil {
			t.Fatal(err)
		}
		exit, err := c.ApplyPending(func() error { t.Fatal("launched untrusted package"); return nil })
		if exit || (err != nil) != (tag == "v0.2.10") {
			t.Fatal(tag, exit, err)
		}
		assertCopy(t, c.dir, false)
	}
}

func TestFailedRelaunchRestoresBothProgramsAndDocs(t *testing.T) {
	data, pub := signedZip(t, "v1.0.0")
	c := newClient(t, pub)
	oldCopy(t, c.dir)
	if err := stage(c.dir, data); err != nil {
		t.Fatal(err)
	}
	denied := errors.New("cannot start executable")
	exit, err := c.ApplyPending(func() error { return denied })
	if !exit || !errors.Is(err, denied) || errors.Is(err, errRestore) {
		t.Fatal("wrong recovery status", exit, err)
	}
	assertCopy(t, c.dir, false)
}

func TestBadTargetLeavesOldFilesInPlace(t *testing.T) {
	data, pub := signedZip(t, "v1.0.0")
	c := newClient(t, pub)
	oldCopy(t, c.dir)
	if err := os.Mkdir(filepath.Join(c.dir, "START HERE.txt"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := stage(c.dir, data); err != nil {
		t.Fatal(err)
	}
	if exit, err := c.ApplyPending(nil); exit || err == nil || c.Status().State != "installFailed" {
		t.Fatal("did not stop at an invalid target", exit, err)
	}
	if err := os.Remove(filepath.Join(c.dir, "START HERE.txt")); err != nil {
		t.Fatal(err)
	}
	assertCopy(t, c.dir, false)
	if exit, err := c.ApplyPending(func() error { return nil }); !exit || err != nil {
		t.Fatal("could not retry after fixing the target", exit, err)
	}
	if exit, err := c.ApplyPending(nil); exit || err != nil {
		t.Fatal("unexpected pending update", exit, err)
	}
	assertCopy(t, c.dir, true)
}

// Run a copy of the test binary as GSpot.exe, so Windows really has the
// target mapped when the installer replaces it. No browser or tray required.
func TestReplaceRunningExecutable(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(self) == "GSpot.exe" && os.Getenv("GSPOT_TEST_APP_DIR") == filepath.Dir(self) {
		c, err := New(self, "v0.2.9")
		if err != nil {
			t.Fatal(err)
		}
		c.publicKey = os.Getenv("GSPOT_TEST_PUBLIC_KEY")
		exit, err := c.ApplyPending(func() error { return nil })
		if err != nil || !exit {
			t.Fatal("Windows blocked replacing the live application", err)
		}
		return
	}
	data, pub := signedZip(t, "v0.2.10")
	dir := t.TempDir()
	oldCopy(t, dir)
	program, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(dir, "GSpot.exe")
	if err := os.WriteFile(target, program, 0700); err != nil {
		t.Fatal(err)
	}
	if err := stage(dir, data); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), target, "-test.run=^TestReplaceRunningExecutable$")
	cmd.Env = append(os.Environ(), "GSPOT_TEST_APP_DIR="+dir, "GSPOT_TEST_PUBLIC_KEY="+pub)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("real executable replacement: %v\n%s", err, output)
	}
	next, err := New(target, "v0.2.10")
	if err != nil {
		t.Fatal(err)
	}
	if exit, err := next.ApplyPending(nil); exit || err != nil {
		t.Fatal("unexpected pending update", exit, err)
	}
	assertCopy(t, dir, true)
}
