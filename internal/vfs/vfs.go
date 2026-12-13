package vfs

import (
	"context"
	"io"
	"io/fs"
	"time"
)

// FileInfo is the subset of file metadata used by both panes and the transfer
// engine.
type FileInfo struct {
	Name      string
	Path      string
	Size      int64
	Mode      fs.FileMode
	ModTime   time.Time
	IsDir     bool
	IsSymlink bool
}

// FS is a local or remote filesystem.
type FS interface {
	Kind() string
	List(ctx context.Context, dir string) ([]FileInfo, error)
	Lstat(ctx context.Context, path string) (FileInfo, error)
	Open(ctx context.Context, path string) (io.ReadCloser, error)
	// Create opens a new file exclusively. Existing paths are never truncated.
	Create(ctx context.Context, path string, mode fs.FileMode) (io.WriteCloser, error)
	Mkdir(ctx context.Context, path string, mode fs.FileMode) error
	MkdirAll(ctx context.Context, path string, mode fs.FileMode) error
	Rename(ctx context.Context, oldPath, newPath string) error
	Remove(ctx context.Context, path string) error
	RealPath(ctx context.Context, path string) (string, error)
	Join(elem ...string) string
	Parent(path string) string
	Base(path string) string
}
