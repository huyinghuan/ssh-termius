package vfs

import (
	"context"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"

	"github.com/pkg/sftp"
)

// Remote is an SFTP-backed filesystem. Paths use POSIX separators.
type Remote struct {
	client *sftp.Client
}

func NewRemote(client *sftp.Client) *Remote {
	return &Remote{client: client}
}

func (r *Remote) Kind() string { return "remote" }

func (r *Remote) List(ctx context.Context, dir string) ([]FileInfo, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	entries, err := r.client.ReadDirContext(ctx, dir)
	if err != nil {
		return nil, err
	}
	out := make([]FileInfo, 0, len(entries))
	for _, info := range entries {
		name := info.Name()
		if !isSafeEntryName(name) {
			continue
		}
		out = append(out, FileInfo{
			Name:      name,
			Path:      path.Join(dir, name),
			Size:      info.Size(),
			Mode:      info.Mode(),
			ModTime:   info.ModTime(),
			IsDir:     info.IsDir(),
			IsSymlink: info.Mode()&fs.ModeSymlink != 0,
		})
	}
	return out, nil
}

func isSafeEntryName(name string) bool {
	if name == "" || name == "." || name == ".." {
		return false
	}
	return !strings.ContainsAny(name, "/\\\x00")
}

func (r *Remote) Lstat(ctx context.Context, p string) (FileInfo, error) {
	if err := ctx.Err(); err != nil {
		return FileInfo{}, err
	}
	info, err := r.client.Lstat(p)
	if err != nil {
		return FileInfo{}, err
	}
	return FileInfo{
		Name:      info.Name(),
		Path:      p,
		Size:      info.Size(),
		Mode:      info.Mode(),
		ModTime:   info.ModTime(),
		IsDir:     info.IsDir(),
		IsSymlink: info.Mode()&fs.ModeSymlink != 0,
	}, nil
}

func (r *Remote) Open(ctx context.Context, p string) (io.ReadCloser, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return r.client.Open(p)
}

func (r *Remote) Create(ctx context.Context, p string, mode fs.FileMode) (io.WriteCloser, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f, err := r.client.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_TRUNC)
	if err != nil {
		return nil, err
	}
	if mode != 0 {
		if err := f.Chmod(mode.Perm()); err != nil {
			_ = f.Close()
			_ = r.client.Remove(p)
			return nil, err
		}
	}
	return f, nil
}

func (r *Remote) Mkdir(ctx context.Context, p string, mode fs.FileMode) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return r.client.Mkdir(p)
}

func (r *Remote) MkdirAll(ctx context.Context, p string, mode fs.FileMode) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return r.client.MkdirAll(p)
}

func (r *Remote) Rename(ctx context.Context, oldPath, newPath string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if _, ok := r.client.HasExtension("posix-rename@openssh.com"); ok {
		if err := r.client.PosixRename(oldPath, newPath); err != nil {
			return fmt.Errorf("rename %s: %w", oldPath, err)
		}
		return nil
	}
	// Try standard SFTP rename first; when the target does not exist this
	// succeeds without touching any existing path.
	renameErr := r.client.Rename(oldPath, newPath)
	if renameErr == nil {
		return nil
	}
	// Only fall back to removing an existing non-directory target when the
	// source definitely exists and the target is a replaceable file/symlink.
	if _, err := r.client.Lstat(oldPath); err != nil {
		return fmt.Errorf("rename %s: %w", oldPath, renameErr)
	}
	info, err := r.client.Lstat(newPath)
	if err != nil || info.IsDir() {
		return fmt.Errorf("rename %s: %w", oldPath, renameErr)
	}
	if err := r.client.Remove(newPath); err != nil {
		return fmt.Errorf("replace %s: %w", newPath, err)
	}
	if err := r.client.Rename(oldPath, newPath); err != nil {
		return fmt.Errorf("rename %s: %w", oldPath, err)
	}
	return nil
}

func (r *Remote) Remove(ctx context.Context, p string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return r.client.Remove(p)
}

func (r *Remote) RealPath(ctx context.Context, p string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return r.client.RealPath(p)
}

func (r *Remote) Join(elem ...string) string { return path.Join(elem...) }
func (r *Remote) Parent(p string) string     { return path.Dir(p) }
func (r *Remote) Base(p string) string       { return path.Base(p) }
