package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// layout is a folder with one OCI artifact, in the format of
// https://github.com/opencontainers/image-spec/blob/v1.1.1/image-layout.md. It is written
// here because it is a few files, and because `docker buildx` would keep a second copy of
// everything in its cache. It is no image that could be pulled with Docker, which allows 127
// layers at most.
type layout struct {
	dir    string
	layers []descriptor
	list   []string // a line for each file, for SOURCES.tsv
}

type descriptor struct {
	MediaType    string            `json:"mediaType"`
	ArtifactType string            `json:"artifactType,omitempty"`
	Digest       string            `json:"digest"`
	Size         int64             `json:"size"`
	Annotations  map[string]string `json:"annotations,omitempty"`
}

const (
	artifactType = "application/vnd.tapeshelf.sources"
	manifestType = "application/vnd.oci.image.manifest.v1+json"
)

func newLayout(dir string) (*layout, error) {
	// Fails if the folder exists, so nothing old gets in and nothing is overwritten.
	if err := os.Mkdir(dir, 0o755); err != nil {
		return nil, err
	}
	return &layout{dir: dir}, os.MkdirAll(filepath.Join(dir, "blobs/sha256"), 0o755)
}

// blob stores what write writes under its checksum.
func (l *layout) blob(mediaType string, write func(io.Writer) error) (descriptor, error) {
	f, err := os.CreateTemp(l.dir, "blob-")
	if err != nil {
		return descriptor{}, err
	}
	hash := sha256.New()
	err = write(io.MultiWriter(f, hash))
	info, statErr := f.Stat()
	if err := errors.Join(err, statErr, f.Chmod(0o644), f.Close()); err != nil {
		return descriptor{}, err
	}
	sum := hex.EncodeToString(hash.Sum(nil))
	return descriptor{MediaType: mediaType, Digest: "sha256:" + sum, Size: info.Size()},
		os.Rename(f.Name(), filepath.Join(l.dir, "blobs/sha256", sum))
}

// add stores a layer. oras saves it as a file with that name.
func (l *layout) add(name string, write func(io.Writer) error) error {
	mediaType := "application/x-tar"
	if strings.HasSuffix(name, ".tsv") {
		mediaType = "text/tab-separated-values"
	}
	d, err := l.blob(mediaType, write)
	d.Annotations = map[string]string{"org.opencontainers.image.title": name}
	l.layers = append(l.layers, d)
	return err
}

// finish writes the list and the manifest, and returns the size of all layers.
func (l *layout) finish(tag, commit string) (size int64, err error) {
	if err := l.add("SOURCES.tsv", func(w io.Writer) error {
		_, err := fmt.Fprintf(w, "archive\tpackage\tversion\tfile\tbytes\tsha256\n%s\n", strings.Join(l.list, "\n"))
		return err
	}); err != nil {
		return 0, err
	}
	for _, d := range l.layers {
		size += d.Size
	}
	text := func(s string) func(io.Writer) error {
		return func(w io.Writer) error { _, err := io.WriteString(w, s); return err }
	}
	config, err := l.blob("application/vnd.oci.empty.v1+json", text("{}"))
	if err != nil {
		return 0, err
	}
	manifest, err := json.Marshal(map[string]any{
		"schemaVersion": 2, "mediaType": manifestType, "artifactType": artifactType,
		"config": config, "layers": l.layers,
		"annotations": map[string]string{"org.opencontainers.image.revision": commit},
	})
	if err != nil {
		return 0, err
	}
	d, err := l.blob(manifestType, text(string(manifest)))
	if err != nil {
		return 0, err
	}
	d.ArtifactType = artifactType
	d.Annotations = map[string]string{"org.opencontainers.image.ref.name": tag}
	index, err := json.Marshal(map[string]any{"schemaVersion": 2, "manifests": []descriptor{d}})
	if err != nil {
		return 0, err
	}
	return size, errors.Join(
		os.WriteFile(filepath.Join(l.dir, "oci-layout"), []byte(`{"imageLayoutVersion":"1.0.0"}`), 0o644),
		os.WriteFile(filepath.Join(l.dir, "index.json"), index, 0o644))
}
