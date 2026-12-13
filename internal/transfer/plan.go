package transfer

import (
	"context"
	"fmt"
	"io/fs"
	"path"
	"strings"

	"sshtui/internal/vfs"
)

// Direction is the transfer direction from the user's perspective.
type Direction string

const (
	Upload      Direction = "upload"
	Download    Direction = "download"
	LeftToRight Direction = "left-to-right"
	RightToLeft Direction = "right-to-left"
)

// Policy controls what happens when a destination already exists.
type Policy string

const (
	PolicyAsk       Policy = "ask"
	PolicyOverwrite Policy = "overwrite"
	PolicySkip      Policy = "skip"
	PolicyRename    Policy = "rename"
)

// Conflict describes one colliding destination path.
type Conflict struct {
	RelPath string
	DstPath string
	IsDir   bool
}

// Entry is one file or directory in a transfer manifest.
type Entry struct {
	RelPath string
	SrcPath string
	DstPath string
	Size    int64
	Mode    fs.FileMode
	IsDir   bool
}

// Plan is a pre-scanned transfer. DstDir must already exist. Include every
// source directory before its subdirectories. Workers process files in a
// separate pass after the directory tree has been prepared.
type Plan struct {
	Direction Direction
	Host      string
	SrcFS     vfs.FS
	DstFS     vfs.FS
	SrcDir    string
	DstDir    string

	Entries    []Entry
	Conflicts  []Conflict
	Warnings   []string
	TotalFiles int
	TotalBytes int64
}

// BuildPlan walks the selected source paths and creates a manifest. It never
// follows symlinks.
func BuildPlan(ctx context.Context, direction Direction, host string, srcFS, dstFS vfs.FS, sourcePaths []string, dstDir string) (*Plan, error) {
	plan := &Plan{
		Direction: direction,
		Host:      host,
		SrcFS:     srcFS,
		DstFS:     dstFS,
		DstDir:    dstDir,
	}
	if len(sourcePaths) == 0 {
		return plan, nil
	}
	plan.SrcDir = srcFS.Parent(sourcePaths[0])

	for _, source := range sourcePaths {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		info, err := srcFS.Lstat(ctx, source)
		if err != nil {
			return nil, fmt.Errorf("stat %s: %w", source, err)
		}
		base := srcFS.Base(source)
		if !isSafeEntryName(base) {
			plan.Warnings = append(plan.Warnings, "skipped unsafe name: "+source)
			continue
		}
		if info.IsSymlink {
			plan.Warnings = append(plan.Warnings, "skipped symlink: "+source)
			continue
		}
		if info.IsDir {
			if sameFilesystem(srcFS, dstFS) && isSubpath(source, dstDir) {
				return nil, fmt.Errorf("cannot copy directory %s into itself (%s)", source, dstDir)
			}
			if err := walkSource(ctx, plan, srcFS, dstFS, source, base, dstDir); err != nil {
				return nil, err
			}
			continue
		}
		if !info.Mode.IsRegular() {
			plan.Warnings = append(plan.Warnings, "skipped special file: "+source)
			continue
		}
		addEntry(ctx, plan, dstFS, Entry{
			RelPath: base,
			SrcPath: source,
			Size:    info.Size,
			Mode:    info.Mode,
		}, dstDir)
	}
	return plan, nil
}

func walkSource(ctx context.Context, plan *Plan, srcFS, dstFS vfs.FS, dir, rel, dstDir string) error {
	info, err := srcFS.Lstat(ctx, dir)
	if err != nil {
		return fmt.Errorf("stat %s: %w", dir, err)
	}
	addEntry(ctx, plan, dstFS, Entry{
		RelPath: rel,
		SrcPath: dir,
		Mode:    info.Mode,
		IsDir:   true,
	}, dstDir)

	children, err := srcFS.List(ctx, dir)
	if err != nil {
		return fmt.Errorf("list %s: %w", dir, err)
	}
	for _, child := range children {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !isSafeEntryName(child.Name) {
			plan.Warnings = append(plan.Warnings, "skipped unsafe name: "+child.Name)
			continue
		}
		childRel := path.Join(rel, child.Name)
		childPath := srcFS.Join(dir, child.Name)
		if child.IsSymlink {
			plan.Warnings = append(plan.Warnings, "skipped symlink: "+childPath)
			continue
		}
		if child.IsDir {
			if err := walkSource(ctx, plan, srcFS, dstFS, childPath, childRel, dstDir); err != nil {
				return err
			}
			continue
		}
		if !child.Mode.IsRegular() {
			plan.Warnings = append(plan.Warnings, "skipped special file: "+childPath)
			continue
		}
		addEntry(ctx, plan, dstFS, Entry{
			RelPath: childRel,
			SrcPath: childPath,
			Size:    child.Size,
			Mode:    child.Mode,
		}, dstDir)
	}
	return nil
}

func addEntry(ctx context.Context, plan *Plan, dstFS vfs.FS, entry Entry, dstDir string) {
	entry.DstPath = dstFS.Join(dstDir, entry.RelPath)
	if !isStrictlyWithinDir(dstDir, entry.DstPath) {
		plan.Warnings = append(plan.Warnings, "skipped path escaping destination: "+entry.RelPath)
		return
	}
	plan.Entries = append(plan.Entries, entry)

	if dstFS != nil {
		if info, err := dstFS.Lstat(ctx, entry.DstPath); err == nil {
			if entry.IsDir && info.IsDir && !info.IsSymlink {
				// Existing directories merge.
			} else {
				plan.Conflicts = append(plan.Conflicts, Conflict{
					RelPath: entry.RelPath,
					DstPath: entry.DstPath,
					IsDir:   entry.IsDir,
				})
			}
		}
	}

	if entry.IsDir {
		return
	}
	plan.TotalFiles++
	plan.TotalBytes += entry.Size
}

func isSafeEntryName(name string) bool {
	if name == "" || name == "." || name == ".." {
		return false
	}
	return !strings.ContainsAny(name, "/\\\x00")
}

func sameFilesystem(srcFS, dstFS vfs.FS) bool {
	if srcFS == nil || dstFS == nil {
		return false
	}
	if srcFS == dstFS {
		return true
	}
	return srcFS.Kind() == "local" && dstFS.Kind() == "local"
}

func cleanPOSIX(p string) string {
	return path.Clean(strings.ReplaceAll(p, "\\", "/"))
}

func isSubpath(parent, child string) bool {
	p := cleanPOSIX(parent)
	c := cleanPOSIX(child)
	if p == c {
		return true
	}
	if p == "/" {
		return strings.HasPrefix(c, "/")
	}
	return strings.HasPrefix(c, p+"/")
}

func isStrictlyWithinDir(dir, target string) bool {
	d := cleanPOSIX(dir)
	t := cleanPOSIX(target)
	if d == t {
		return false
	}
	if d == "/" {
		return strings.HasPrefix(t, "/") && len(t) > 1
	}
	return strings.HasPrefix(t, d+"/")
}
