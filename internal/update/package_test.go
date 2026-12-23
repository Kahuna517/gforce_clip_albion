package update

import (
	"archive/zip"
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"os"
	"slices"
	"strings"
	"testing"
)

func testKey(t *testing.T) (*ecdsa.PrivateKey, string) {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pub, err := x509.MarshalPKIXPublicKey(&priv.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	return priv, base64.StdEncoding.EncodeToString(pub)
}

func testZip(t *testing.T, files []string, comment string, modify func(*zip.FileHeader) []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	if err := w.SetComment(comment); err != nil {
		t.Fatal(err)
	}
	for _, name := range files {
		h := &zip.FileHeader{Name: name, Method: zip.Deflate}
		data := []byte("new " + name)
		if modify != nil {
			data = modify(h)
		}
		f, err := w.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func signedZip(t *testing.T, tag string) ([]byte, string) {
	t.Helper()
	priv, pub := testKey(t)
	data, err := sign(testZip(t, names[:], "", nil), tag, priv)
	if err != nil {
		t.Fatal(err)
	}
	return data, pub
}

func TestStableVersions(t *testing.T) {
	for _, invalid := range []string{"dev", "1.2.3", "V1.2.3", "v1", "v01.2.3", "v0.2.1-rc.3", "v1.2.3+build",
		"v+1.2.3", "v1..3", "v1.2.3.4", "v1.2.3/../../", "v4294967296.1.0", "v1.2.3\n"} {
		if _, err := version(invalid); err == nil {
			t.Errorf("accepted %q", invalid)
		}
	}
	var prev [3]uint64
	for _, tag := range []string{"v0.0.1", "v0.2.9", "v0.2.10", "v0.10.0", "v1.0.0"} {
		v, err := version(tag)
		if err != nil || slices.Compare(prev[:], v[:]) >= 0 {
			t.Fatalf("out of order %s after %v: %v", tag, prev, err)
		}
		prev = v
	}
}

func TestPublisherSignatureBindsEveryFileAndVersion(t *testing.T) {
	data, pub := signedZip(t, "v0.2.1")
	if b, err := verify(data, pub); err != nil || b.tag != "v0.2.1" || len(b.files) != len(names) {
		t.Fatal(b, err)
	}
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		changed := testZip(t, names[:], z.Comment, func(h *zip.FileHeader) []byte {
			if h.Name == name {
				return []byte("tampered")
			}
			return []byte("new " + h.Name)
		})
		if _, err := verify(changed, pub); err == nil {
			t.Fatal("accepted a replacement", name)
		}
	}
	for _, bad := range [][]byte{testZip(t, names[:], "", nil), data[:len(data)-1],
		testZip(t, names[:], strings.Replace(z.Comment, "v0.2.1", "v0.2.2", 1), nil)} {
		if _, err := verify(bad, pub); err == nil {
			t.Fatal("accepted broken signature or version")
		}
	}
	priv, wrong := testKey(t)
	if _, err := verify(data, wrong); err == nil {
		t.Fatal("trusted a different publisher")
	}
	der, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := SignRelease(data, "v0.2.1", der); err == nil {
		t.Fatal("signed an official build using a different private key")
	}
}

func TestRejectUnexpectedOrUnsafePackageMembers(t *testing.T) {
	priv, _ := testKey(t)
	for _, bad := range []string{"../GSpot.exe", "C:/Windows/other", "capture/GSpot.Capture.exe", "GSpot.exe:other", "extra.cmd"} {
		files := names
		files[0] = bad
		if _, err := sign(testZip(t, files[:], "", nil), "v1.0.0", priv); err == nil {
			t.Fatal("accepted", bad)
		}
	}
	for _, bad := range [][]byte{
		testZip(t, names[:2], "", nil),
		testZip(t, names[:], "", func(h *zip.FileHeader) []byte { h.SetMode(os.ModeSymlink | 0777); return []byte("target") }),
		testZip(t, names[:], "", func(*zip.FileHeader) []byte { return nil }),
	} {
		if _, err := sign(bad, "v1.0.0", priv); err == nil {
			t.Fatal("signed an invalid bundle")
		}
	}
}
