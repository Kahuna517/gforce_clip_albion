package update

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"time"
)

const (
	pending  = ".gspot-next.zip"
	previous = ".gspot-previous.exe.bak"
)

// Windows keeps the final link to a mapped executable locked. Once the new
// process has started and the old one exits, the backup can be removed.
func cleanupPrevious(root *os.Root) {
	info, err := root.Lstat(previous)
	if err != nil || !info.Mode().IsRegular() {
		return
	}
	for range 10 {
		if err := root.Remove(previous); !errors.Is(err, os.ErrPermission) {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func stage(dir string, data []byte) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	tmp := ".gspot-download-" + rand.Text()
	f, err := root.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer root.Remove(tmp)
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if err := errors.Join(err, f.Close()); err != nil {
		return err
	}
	return root.Rename(tmp, pending)
}

// ApplyPending runs after acquiring the single-instance port, before loading
// the profile or starting the reader. A bad update never blocks normal use.
// The caller must exit if we handed off the port or could not restore a file.
func (c *Client) ApplyPending(relaunch func() error) (exit bool, err error) {
	root, err := os.OpenRoot(c.dir)
	if err != nil {
		c.set("installFailed", "")
		return false, err
	}
	defer root.Close()
	cleanupPrevious(root)
	info, err := root.Lstat(pending)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxArchive {
		c.set("invalid", "")
		return false, errors.New("invalid staged update")
	}
	f, err := root.Open(pending)
	if err != nil {
		c.set("installFailed", "")
		return false, err
	}
	data, err := io.ReadAll(io.LimitReader(f, maxArchive+1))
	f.Close()
	if err != nil {
		c.set("installFailed", "")
		return false, err
	}
	// Recheck the signature from disk. No writable local file is a trust source.
	b, err := verify(data, c.publicKey)
	if err != nil {
		c.set("invalid", "")
		return false, err
	}
	next, _ := version(b.tag) // unpack already validated the tag.
	if slices.Compare(next[:], c.current[:]) <= 0 {
		return false, root.Remove(pending)
	}
	err = install(root, b, func() error {
		if err := root.Remove(pending); err != nil {
			return err
		}
		exit = true
		return relaunch()
	})
	if err != nil {
		c.set("installFailed", b.tag)
	}
	return exit || errors.Is(err, errRestore), err
}

var errRestore = errors.New("could not restore the previous GSpot files")

// Stage and back up every target before the first replacement. Root.Rename
// uses Windows POSIX rename semantics on NTFS, including for the running EXE.
// The signed pending ZIP remains until the last rename so an interrupted
// install is retried on the next launch.
func install(root *os.Root, b *bundle, launch func() error) (err error) {
	info, err := root.Lstat("capture")
	if err != nil || !info.IsDir() {
		return errors.New("keep the original capture folder next to GSpot.exe")
	}
	work := ".gspot-install-" + rand.Text()
	if err := root.Mkdir(work, 0700); err != nil {
		return err
	}
	var existed [len(names)]bool
	backup := func(name string) string {
		if name == "GSpot.exe" {
			return previous
		}
		return filepath.Join(work, "old-"+filepath.Base(name))
	}
	swapped := 0
	defer func() {
		if err != nil {
			for i := swapped - 1; i >= 0; i-- {
				name := names[i]
				var undo error
				if existed[i] {
					undo = root.Rename(backup(name), name)
				} else {
					undo = root.Remove(name)
				}
				if undo != nil {
					err = errors.Join(err, fmt.Errorf("%w (backup in %s): %w", errRestore, work, undo))
				}
			}
		}
		if !errors.Is(err, errRestore) {
			if err != nil && existed[len(names)-1] {
				root.Remove(previous)
			}
			root.RemoveAll(work)
		}
	}()
	for i, name := range names {
		base := filepath.Base(name)
		info, err := root.Lstat(name)
		if err == nil {
			if !info.Mode().IsRegular() || info.Size() > maxExpanded {
				return fmt.Errorf("unexpected existing file for %s", name)
			}
			// NTFS needs another link to the running image before it can
			// atomically replace GSpot.exe. All backups stay on this volume.
			if err := root.Link(name, backup(name)); err != nil {
				return err
			}
			existed[i] = true
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err := root.WriteFile(filepath.Join(work, base), b.files[name], 0600); err != nil {
			return err
		}
	}
	for _, name := range names {
		if err := root.Rename(filepath.Join(work, filepath.Base(name)), name); err != nil {
			return err
		}
		swapped++
	}
	return launch()
}
