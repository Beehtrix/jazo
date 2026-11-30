// SPDX-License-Identifier: AGPL-3.0-only
// SPDX-FileCopyrightText: 2026 JAZO

package opimage

import (
	"archive/tar"
	"bytes"
	"fmt"
	"io"
	"time"

	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/empty"
	"github.com/google/go-containerregistry/pkg/v1/mutate"
	"github.com/google/go-containerregistry/pkg/v1/tarball"
	"github.com/google/go-containerregistry/pkg/v1/types"
)

const (
	// OperatorEntrypoint is the path of the operator binary in its image.
	OperatorEntrypoint = "/jazo-operator"
	// APIEntrypoint is the path of the jazo-api binary in its image.
	APIEntrypoint = "/jazo-api"
	// nonRootID is the uid and gid of the operator (the distroless "nonroot" user).
	nonRootID = 65532
)

// Build returns a scratch image whose single layer holds binary at
// entrypoint (OperatorEntrypoint or APIEntrypoint; mode 0755, owned by
// 65532:65532), run as 65532:65532. arch is the Go architecture (amd64 or
// arm64). The output depends only on its inputs: identical inputs give the
// same digest.
func Build(entrypoint string, binary []byte, arch string, created time.Time) (v1.Image, error) {
	if entrypoint != OperatorEntrypoint && entrypoint != APIEntrypoint {
		return nil, fmt.Errorf("unsupported image entrypoint %q", entrypoint)
	}
	if arch != "amd64" && arch != "arm64" {
		return nil, fmt.Errorf("unsupported image architecture %q (want amd64 or arm64)", arch)
	}
	layerTar, err := tarFile(entrypoint, binary, created)
	if err != nil {
		return nil, err
	}
	layer, err := tarball.LayerFromOpener(func() (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(layerTar)), nil
	}, tarball.WithMediaType(types.OCILayer))
	if err != nil {
		return nil, fmt.Errorf("image layer: %w", err)
	}

	base := mutate.MediaType(empty.Image, types.OCIManifestSchema1)
	base = mutate.ConfigMediaType(base, types.OCIConfigJSON)
	img, err := mutate.AppendLayers(base, layer)
	if err != nil {
		return nil, fmt.Errorf("image: %w", err)
	}
	cf, err := img.ConfigFile()
	if err != nil {
		return nil, err
	}
	cf = cf.DeepCopy()
	cf.Architecture = arch
	cf.OS = "linux"
	cf.Created = v1.Time{Time: created}
	cf.Config = v1.Config{
		User:       fmt.Sprintf("%d:%d", nonRootID, nonRootID),
		Entrypoint: []string{entrypoint},
		WorkingDir: "/",
	}
	img, err = mutate.ConfigFile(img, cf)
	if err != nil {
		return nil, fmt.Errorf("image config: %w", err)
	}
	return img, nil
}

// tarFile returns an uncompressed tar holding only the binary at entrypoint.
func tarFile(entrypoint string, binary []byte, modTime time.Time) ([]byte, error) {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	if err := tw.WriteHeader(&tar.Header{
		Typeflag: tar.TypeReg,
		Name:     entrypoint[1:],
		Mode:     0o755,
		Uid:      nonRootID,
		Gid:      nonRootID,
		Size:     int64(len(binary)),
		ModTime:  modTime,
		Format:   tar.FormatPAX,
	}); err != nil {
		return nil, err
	}
	if _, err := tw.Write(binary); err != nil {
		return nil, err
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
