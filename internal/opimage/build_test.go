// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package opimage

import (
	"archive/tar"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/google/go-containerregistry/pkg/v1/types"
)

var created = time.Date(2026, 11, 8, 0, 0, 0, 0, time.UTC)

func TestBuildProducesSingleLayerNonRootImage(t *testing.T) {
	for _, entrypoint := range []string{OperatorEntrypoint, APIEntrypoint} {
		for _, arch := range []string{"amd64", "arm64"} {
			t.Run(entrypoint[1:]+"/"+arch, func(t *testing.T) {
				testBuildImage(t, entrypoint, arch)
			})
		}
	}
}

func testBuildImage(t *testing.T, entrypoint, arch string) {
	bin := []byte("binary-" + arch)
	img, err := Build(entrypoint, bin, arch, created)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	m, err := img.Manifest()
	if err != nil {
		t.Fatal(err)
	}
	if m.MediaType != types.OCIManifestSchema1 || m.Config.MediaType != types.OCIConfigJSON {
		t.Errorf("media types = %s, %s", m.MediaType, m.Config.MediaType)
	}
	if len(m.Layers) != 1 {
		t.Fatalf("layers = %d, want 1", len(m.Layers))
	}
	cf, err := img.ConfigFile()
	if err != nil {
		t.Fatal(err)
	}
	if cf.Architecture != arch || cf.OS != "linux" {
		t.Errorf("platform = %s/%s", cf.OS, cf.Architecture)
	}
	if cf.Config.User != "65532:65532" {
		t.Errorf("user = %q", cf.Config.User)
	}
	if len(cf.Config.Entrypoint) != 1 || cf.Config.Entrypoint[0] != entrypoint {
		t.Errorf("entrypoint = %v", cf.Config.Entrypoint)
	}
	if !cf.Created.Equal(created) {
		t.Errorf("created = %v", cf.Created)
	}

	layers, err := img.Layers()
	if err != nil {
		t.Fatal(err)
	}
	rc, err := layers[0].Uncompressed()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rc.Close() }()
	tr := tar.NewReader(rc)
	hdr, err := tr.Next()
	if err != nil {
		t.Fatal(err)
	}
	if hdr.Name != entrypoint[1:] || hdr.Mode != 0o755 || hdr.Uid != 65532 || hdr.Gid != 65532 {
		t.Errorf("entry = %s mode %o uid %d gid %d", hdr.Name, hdr.Mode, hdr.Uid, hdr.Gid)
	}
	got, err := io.ReadAll(tr)
	if err != nil || string(got) != string(bin) {
		t.Errorf("content = %q, %v", got, err)
	}
	if _, err := tr.Next(); !errors.Is(err, io.EOF) {
		t.Errorf("more than one entry in the layer: %v", err)
	}

}

func TestBuildIsDeterministic(t *testing.T) {
	for _, entrypoint := range []string{OperatorEntrypoint, APIEntrypoint} {
		if a, b := digestOf(t, entrypoint), digestOf(t, entrypoint); a != b {
			t.Fatalf("%s: digests differ: %s vs %s", entrypoint, a, b)
		}
	}
	if digestOf(t, OperatorEntrypoint) == digestOf(t, APIEntrypoint) {
		t.Fatal("operator and API images share a digest")
	}
}

func digestOf(t *testing.T, entrypoint string) string {
	t.Helper()
	img, err := Build(entrypoint, []byte("same binary"), "arm64", created)
	if err != nil {
		t.Fatal(err)
	}
	d, err := img.Digest()
	if err != nil {
		t.Fatal(err)
	}
	return d.String()

}

func TestBuildRejectsUnknownEntrypoint(t *testing.T) {
	_, err := Build("/other", []byte("x"), "amd64", created)
	if err == nil || !strings.Contains(err.Error(), `"/other"`) {
		t.Fatalf("err = %v", err)
	}
}

func TestBuildRejectsUnknownArch(t *testing.T) {
	if _, err := Build(APIEntrypoint, []byte("x"), "s390x", created); err == nil {
		t.Fatal("Build accepted s390x")
	}
	if _, err := Build("/other", []byte("x"), "amd64", created); err == nil {
		t.Fatal("Build accepted an unknown entrypoint")
	}
}
