// Package update handles signed, portable GSpot releases for Windows.
package update

import (
	"archive/zip"
	"bytes"
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
)

const (
	Asset       = "GSpot-Albion-EU-Quick-Start.zip"
	maxArchive  = 32 << 20
	maxExpanded = 64 << 20
	// Only the public half of the publisher's P-256 key belongs in the app.
	publisher = "MFkwEwYHKoZIzj0CAQYIKoZIzj0DAQcDQgAErqbmRpJ+IjEbEVAWb+y4eQpF4DGNkhctChpplJzkN+2z+ClQcOO3zSgFZaPmMRDLRcWAbbzxdISY7GGWYxr+gA=="
)

// This fixed list is both the signature order and the install order. The
// executable is the last file switched. Never use a downloaded path as a target.
var names = [...]string{
	"README.md", "START HERE.txt", "THIRD_PARTY_NOTICES.txt",
	"capture/Source.zip", "capture/GSpot.Capture.exe", "GSpot.exe",
}

func version(tag string) ([3]uint64, error) {
	var v [3]uint64
	parts := strings.Split(strings.TrimPrefix(tag, "v"), ".")
	if !strings.HasPrefix(tag, "v") || len(parts) != len(v) {
		return v, errors.New("expected a stable tag like v0.2.1")
	}
	for i, part := range parts {
		n, err := strconv.ParseUint(part, 10, 32)
		if err != nil || strconv.FormatUint(n, 10) != part {
			return v, errors.New("expected a stable tag like v0.2.1")
		}
		v[i] = n
	}
	return v, nil
}

type bundle struct {
	tag   string
	files map[string][]byte
}

// Sign the version, names and contents, independently of ZIP timestamps,
// compression and Windows file attributes. The ZIP comment travels with the
// single file the publisher attaches to the release.
func (b *bundle) digest() []byte {
	h := sha256.New()
	fmt.Fprintf(h, "%s\n%s\n", Asset, b.tag)
	for _, name := range names {
		fmt.Fprintf(h, "%x  %s\n", sha256.Sum256(b.files[name]), name)
	}
	return h.Sum(nil)
}

func unpack(z *zip.Reader, tag string) (*bundle, error) {
	if _, err := version(tag); err != nil {
		return nil, err
	}
	if len(z.File) != len(names) {
		return nil, errors.New("incomplete GSpot package")
	}
	b := &bundle{tag: tag, files: make(map[string][]byte)}
	left := uint64(maxExpanded)
	for _, f := range z.File {
		if !slices.Contains(names[:], f.Name) || b.files[f.Name] != nil || !f.Mode().IsRegular() ||
			f.UncompressedSize64 == 0 || f.UncompressedSize64 > left {
			return nil, errors.New("unexpected file in GSpot package")
		}
		r, err := f.Open()
		if err != nil {
			return nil, err
		}
		data, err := io.ReadAll(io.LimitReader(r, int64(f.UncompressedSize64)+1))
		r.Close()
		if err != nil || uint64(len(data)) != f.UncompressedSize64 {
			return nil, errors.New("damaged GSpot package")
		}
		b.files[f.Name] = data
		left -= uint64(len(data))
	}
	return b, nil
}

func verify(data []byte, publicKey string) (*bundle, error) {
	if len(data) > maxArchive {
		return nil, errors.New("GSpot package is too large")
	}
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, err
	}
	tag, encoded, ok := strings.Cut(z.Comment, " ")
	sig, err := base64.StdEncoding.DecodeString(encoded)
	if !ok || err != nil {
		return nil, errors.New("missing GSpot signature")
	}
	der, err := base64.StdEncoding.DecodeString(publicKey)
	if err != nil {
		return nil, err
	}
	key, err := x509.ParsePKIXPublicKey(der)
	pub, ok := key.(*ecdsa.PublicKey)
	if err != nil || !ok {
		return nil, errors.New("invalid GSpot publisher key")
	}
	b, err := unpack(z, tag)
	if err != nil {
		return nil, err
	}
	if !ecdsa.VerifyASN1(pub, b.digest(), sig) {
		return nil, errors.New("invalid GSpot signature")
	}
	return b, nil
}

// SignRelease is used only by the publisher. Verify the result against the
// same pinned public key as the clients before replacing any release ZIP.
func SignRelease(data []byte, tag string, privateDER []byte) ([]byte, error) {
	key, err := x509.ParsePKCS8PrivateKey(privateDER)
	priv, ok := key.(*ecdsa.PrivateKey)
	if err != nil || !ok {
		return nil, errors.New("expected a PKCS#8 ECDSA release key")
	}
	out, err := sign(data, tag, priv)
	if err != nil {
		return nil, err
	}
	if _, err = verify(out, publisher); err != nil {
		return nil, fmt.Errorf("cannot verify the release with GSpot's public key: %w", err)
	}
	return out, nil
}

func sign(data []byte, tag string, priv *ecdsa.PrivateKey) ([]byte, error) {
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, err
	}
	b, err := unpack(z, tag)
	if err != nil {
		return nil, err
	}
	sig, err := ecdsa.SignASN1(rand.Reader, priv, b.digest())
	if err != nil {
		return nil, err
	}
	var result bytes.Buffer
	writer := zip.NewWriter(&result)
	if err := writer.SetComment(tag + " " + base64.StdEncoding.EncodeToString(sig)); err != nil {
		return nil, err
	}
	for _, f := range z.File {
		if err := writer.Copy(f); err != nil {
			return nil, err
		}
	}
	if err := writer.Close(); err != nil {
		return nil, err
	}
	return result.Bytes(), nil
}
