// Command signrelease writes the signed Quick Start ZIP for GitHub Releases.
package main

import (
	"fmt"
	"os"
	"path/filepath"

	"gspot/internal/update"
)

func main() {
	if len(os.Args) != 5 {
		fmt.Fprintln(os.Stderr, "usage: signrelease vX.Y.Z key.p8 unsigned.zip output.zip")
		os.Exit(2)
	}
	if err := writeRelease(os.Args[1], os.Args[2], os.Args[3], os.Args[4]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func writeRelease(tag, keyPath, input, output string) error {
	key, err := os.ReadFile(keyPath)
	if err != nil {
		return err
	}
	data, err := os.ReadFile(input)
	if err != nil {
		return err
	}
	signed, err := update.SignRelease(data, tag, key)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(output), ".signed-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(signed)
	closeErr := tmp.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(tmp.Name(), output)
}
