package transfer

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"sshtui/internal/vfs"
)

// JobState is the lifecycle state of a transfer job.
type JobState string

const (
	JobQueued   JobState = "queued"
	JobRunning  JobState = "running"
	JobDone     JobState = "done"
	JobFailed   JobState = "failed"
	JobCanceled JobState = "canceled"
)

// Manager runs transfer jobs one at a time. Files inside a job are copied by a
// small worker pool.
type Manager struct {
	workers int
	atomic  bool

	mu        sync.Mutex
	jobs      []*job
	running   bool
	seq       int
	completed int
	wg        sync.WaitGroup
}

type job struct {
	id     string
	plan   *Plan
	policy Policy
	ctx    context.Context
	cancel context.CancelFunc

	state       JobState
	started     time.Time
	finished    time.Time
	current     string
	activeFiles map[string]struct{}
	lastErr     string

	reserveMu sync.Mutex
	reserved  map[string]bool

	doneFiles    atomic.Int64
	failed       atomic.Int64
	skipped      atomic.Int64
	doneBytes    atomic.Int64
	skippedBytes atomic.Int64
}

// JobInfo is a point-in-time snapshot for the UI.
type JobInfo struct {
	ID          string
	Direction   Direction
	Host        string
	Source      string
	Destination string
	State       JobState

	TotalFiles int
	DoneFiles  int
	Failed     int
	Skipped    int
	TotalBytes int64
	DoneBytes  int64

	Percent  float64
	SpeedBps float64
	ETA      time.Duration
	Current  string
	Error    string
	Warnings []string
}

func NewManager(workers int) *Manager {
	return NewManagerWithOptions(workers, true)
}

// NewManagerWithOptions creates a transfer manager with explicit worker count
// and atomic temp+rename toggle.
func NewManagerWithOptions(workers int, atomicWrites bool) *Manager {
	if workers < 1 {
		workers = 1
	}
	if workers > 4 {
		workers = 4
	}
	return &Manager{
		workers: workers,
		atomic:  atomicWrites,
	}
}

// Start queues a plan and starts the sequential queue runner when needed.
func (m *Manager) Start(plan *Plan, policy Policy) string {
	if plan == nil {
		return ""
	}
	if policy == "" {
		policy = PolicyOverwrite
	}
	ctx, cancel := context.WithCancel(context.Background())
	planCopy := *plan
	planCopy.Entries = append([]Entry(nil), plan.Entries...)
	planCopy.Conflicts = append([]Conflict(nil), plan.Conflicts...)
	planCopy.Warnings = append([]string(nil), plan.Warnings...)
	j := &job{
		plan:        &planCopy,
		policy:      policy,
		ctx:         ctx,
		cancel:      cancel,
		state:       JobQueued,
		activeFiles: make(map[string]struct{}),
		reserved:    make(map[string]bool),
	}

	m.mu.Lock()
	m.seq++
	j.id = fmt.Sprintf("job-%d", m.seq)
	m.jobs = append(m.jobs, j)
	start := !m.running
	if start {
		m.running = true
		m.wg.Add(1)
	}
	m.mu.Unlock()

	if start {
		go m.runQueue()
	}
	return j.id
}

func (m *Manager) runQueue() {
	defer m.wg.Done()
	for {
		m.mu.Lock()
		var next *job
		for _, j := range m.jobs {
			if j.state == JobQueued {
				next = j
				break
			}
		}
		if next == nil {
			m.running = false
			m.mu.Unlock()
			return
		}
		next.state = JobRunning
		next.started = time.Now()
		m.mu.Unlock()

		m.runJob(next)
	}
}

func (m *Manager) runJob(j *job) {
	plan := j.plan
	skippedDirs := make(map[string]bool)
	dirRenames := make(map[string]string)

	// Create directories first. Existing directories merge; non-directory
	// collisions follow the conflict policy.
	for _, entry := range plan.Entries {
		if !entry.IsDir {
			continue
		}
		if err := j.ctx.Err(); err != nil {
			m.finishJob(j, JobCanceled, "")
			return
		}
		if hasSkippedAncestor(entry.RelPath, skippedDirs) {
			skippedDirs[entry.RelPath] = true
			continue
		}
		skip, err := j.prepareDirectory(entry, dirRenames)
		if err != nil {
			if j.ctx.Err() != nil {
				m.finishJob(j, JobCanceled, "")
				return
			}
			m.setJobError(j, fmt.Sprintf("mkdir %s: %v", entry.RelPath, err))
		}
		// Never let a failed parent (including a symlink) through to the
		// file workers, even if the rest of the job can continue.
		if skip || err != nil {
			skippedDirs[entry.RelPath] = true
		}
	}

	tasks := make(chan Entry)
	var wg sync.WaitGroup
	for i := 0; i < m.workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for entry := range tasks {
				if j.ctx.Err() != nil {
					return
				}
				m.copyEntry(j, entry)
			}
		}()
	}

	for _, entry := range plan.Entries {
		if entry.IsDir {
			continue
		}
		if hasSkippedAncestor(entry.RelPath, skippedDirs) {
			j.skipped.Add(1)
			j.doneFiles.Add(1)
			j.skippedBytes.Add(entry.Size)
			continue
		}
		if mappedRel := applyDirRenames(entry.RelPath, dirRenames); mappedRel != entry.RelPath {
			entry.RelPath = mappedRel
			entry.DstPath = plan.DstFS.Join(plan.DstDir, mappedRel)
		}
		select {
		case tasks <- entry:
		case <-j.ctx.Done():
			close(tasks)
			wg.Wait()
			m.finishJob(j, JobCanceled, "")
			return
		}
	}
	close(tasks)
	wg.Wait()

	if j.ctx.Err() != nil {
		m.finishJob(j, JobCanceled, "")
		return
	}
	m.mu.Lock()
	errText := j.lastErr
	m.mu.Unlock()
	if j.failed.Load() > 0 || errText != "" {
		m.finishJob(j, JobFailed, errText)
		return
	}
	m.finishJob(j, JobDone, "")
}

func (j *job) prepareDirectory(entry Entry, renames map[string]string) (skip bool, err error) {
	dst := j.plan.DstFS
	rel := applyDirRenames(entry.RelPath, renames)
	target := dst.Join(j.plan.DstDir, rel)
	info, err := dst.Lstat(j.ctx, target)
	switch {
	case errors.Is(err, os.ErrNotExist):
		// Create just this component. Its parent must already be ready.
	case err != nil:
		return false, err
	case info.IsDir && !info.IsSymlink:
		return false, nil
	case j.policy == PolicySkip:
		return true, nil
	case j.policy == PolicyRename:
		target, err = j.uniqueDestination(j.ctx, dst, target)
		if err != nil {
			return false, err
		}
		renames[entry.RelPath] = path.Join(path.Dir(rel), dst.Base(target))
	default:
		return false, errors.New("destination exists as a non-directory")
	}
	return false, dst.Mkdir(j.ctx, target, entry.Mode.Perm())
}

func hasSkippedAncestor(rel string, skippedDirs map[string]bool) bool {
	if len(skippedDirs) == 0 {
		return false
	}
	cur := rel
	for {
		if skippedDirs[cur] {
			return true
		}
		parent := path.Dir(cur)
		if parent == "." || parent == "/" || parent == cur {
			return false
		}
		cur = parent
	}
}

func applyDirRenames(rel string, dirRenames map[string]string) string {
	if len(dirRenames) == 0 {
		return rel
	}
	// Apply the deepest matching directory prefix first.
	bestPrefix := ""
	for oldPrefix := range dirRenames {
		if rel == oldPrefix || strings.HasPrefix(rel, oldPrefix+"/") {
			if len(oldPrefix) > len(bestPrefix) {
				bestPrefix = oldPrefix
			}
		}
	}
	if bestPrefix == "" {
		return rel
	}
	newPrefix := dirRenames[bestPrefix]
	if rel == bestPrefix {
		return newPrefix
	}
	return newPrefix + strings.TrimPrefix(rel, bestPrefix)
}

func (m *Manager) copyEntry(j *job, entry Entry) {
	m.beginFile(j, entry.RelPath)
	defer m.endFile(j, entry.RelPath)

	dst, err := j.resolveDestination(entry)
	if err == nil {
		if dst.skip || (sameFilesystem(j.plan.SrcFS, j.plan.DstFS) && cleanPOSIX(entry.SrcPath) == cleanPOSIX(dst.path)) {
			j.skipped.Add(1)
			j.doneFiles.Add(1)
			j.skippedBytes.Add(entry.Size)
			return
		}
		err = m.copyFile(j, entry, dst)
	}
	if err != nil {
		if j.ctx.Err() == nil && !errors.Is(err, context.Canceled) {
			m.recordFailure(j, entry, err)
		}
		return
	}
	j.doneFiles.Add(1)
}

type destination struct {
	path    string
	skip    bool
	replace bool
}

func (j *job) resolveDestination(entry Entry) (destination, error) {
	j.reserveMu.Lock()
	defer j.reserveMu.Unlock()

	dst := destination{path: entry.DstPath}
	info, err := j.plan.DstFS.Lstat(j.ctx, dst.path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return destination{}, err
	}
	if err == nil && info.IsDir {
		return destination{}, errors.New("destination is a directory")
	}
	if err == nil || j.reserved[dst.path] {
		switch j.policy {
		case PolicySkip:
			return destination{skip: true}, nil
		case PolicyRename:
			dst.path, err = j.uniqueDestinationLocked(j.ctx, j.plan.DstFS, dst.path)
			if err != nil {
				return destination{}, err
			}
		case PolicyOverwrite:
			dst.replace = true
		default:
			return destination{}, errors.New("destination exists and conflict policy is ask")
		}
	}
	j.reserved[dst.path] = true
	return dst, nil
}

func (m *Manager) copyFile(j *job, entry Entry, dst destination) error {
	ctx, fs := j.ctx, j.plan.DstFS
	// Independent sessions may refer to the same file. Never truncate an
	// existing destination, even when new files are configured for direct I/O.
	target := dst.path
	if m.atomic || dst.replace {
		target = tempPath(fs, fs.Parent(dst.path))
	}

	src, err := j.plan.SrcFS.Open(ctx, entry.SrcPath)
	if err != nil {
		return err
	}
	mode := entry.Mode
	if mode == 0 {
		mode = 0o644
	}
	out, err := fs.Create(ctx, target, mode.Perm())
	if err != nil {
		_ = src.Close()
		return err
	}
	// Create is exclusive, so cleanup only touches a file this job created.
	committed := false
	defer func() {
		if committed {
			return
		}
		cleanup := func() error { return fs.Remove(context.Background(), target) }
		if fs.Kind() == "remote" {
			// An unresponsive server may also block the remove request.
			_ = m.awaitRemoteIO(ctx, cleanup)
		} else {
			_ = cleanup()
		}
	}()

	stream := func() error { return j.streamAndClose(src, out, entry.Size) }
	if j.plan.SrcFS.Kind() == "remote" || fs.Kind() == "remote" {
		err = m.awaitRemoteIO(ctx, stream)
	} else {
		err = stream()
	}
	if err != nil {
		return err
	}
	info, err := fs.Lstat(ctx, target)
	if err != nil {
		return err
	}
	if !info.Mode.IsRegular() || info.IsSymlink || info.Size != entry.Size {
		return fmt.Errorf("destination verification failed: got %d bytes, expected %d", info.Size, entry.Size)
	}
	if target != dst.path {
		if err := fs.Rename(ctx, target, dst.path); err != nil {
			return err
		}
	}
	committed = true
	return nil
}

// pkg/sftp holds a file mutex while waiting for replies. File.Close cannot
// interrupt such a request. On cancellation, let the queue advance after a
// grace period, but track the outstanding I/O until shutdown closes the pipes.
// Only stream and cleanup operations may outlive a job, never the final rename.
func (m *Manager) awaitRemoteIO(ctx context.Context, op func() error) error {
	done := make(chan error, 1)
	m.wg.Go(func() { done <- op() })
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		select {
		case <-done:
		case <-time.After(300 * time.Millisecond):
		}
		return ctx.Err()
	}
}

// This may unwind after finishJob releases the plan. Only use the owned
// handles, immutable context and atomic progress counter here.
func (j *job) streamAndClose(src io.ReadCloser, dst io.WriteCloser, expected int64) error {
	ctx := j.ctx
	closeSrc := sync.OnceFunc(func() { _ = src.Close() })
	closeDst := sync.OnceValue(dst.Close)
	stopSrc := context.AfterFunc(ctx, closeSrc)
	stopDst := context.AfterFunc(ctx, func() { _ = closeDst() })
	defer stopSrc()
	defer stopDst()
	defer closeSrc()
	written, err := copyWithProgress(ctx, dst, src, func(n int64) {
		if ctx.Err() == nil {
			j.doneBytes.Add(n)
		}
	})
	closeErr := closeDst()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if written != expected {
		return fmt.Errorf("source size changed: copied %d bytes, expected %d", written, expected)
	}
	return ctx.Err()
}

func (j *job) uniqueDestination(ctx context.Context, fs vfs.FS, dst string) (string, error) {
	j.reserveMu.Lock()
	defer j.reserveMu.Unlock()
	renamed, err := j.uniqueDestinationLocked(ctx, fs, dst)
	if err != nil {
		return "", err
	}
	j.reserved[renamed] = true
	return renamed, nil
}

func (j *job) uniqueDestinationLocked(ctx context.Context, fs vfs.FS, dst string) (string, error) {
	parent := fs.Parent(dst)
	base := fs.Base(dst)
	stem, ext := splitStemExt(base)
	for i := 1; i < 1000; i++ {
		candidate := fs.Join(parent, fmt.Sprintf("%s (%d)%s", stem, i, ext))
		if j.reserved[candidate] {
			continue
		}
		_, err := fs.Lstat(ctx, candidate)
		if errors.Is(err, os.ErrNotExist) {
			return candidate, nil
		}
		if err != nil {
			return "", err
		}
	}
	return "", fmt.Errorf("cannot find free name for %s", dst)
}

func splitStemExt(base string) (stem, ext string) {
	ext = path.Ext(base)
	stem = strings.TrimSuffix(base, ext)
	// Preserve dotfiles such as ".gitignore" instead of splitting into "" + ".gitignore".
	if stem == "" {
		return base, ""
	}
	return stem, ext
}

func (m *Manager) recordFailure(j *job, entry Entry, err error) {
	j.failed.Add(1)
	j.doneFiles.Add(1)
	m.setJobError(j, fmt.Sprintf("%s: %v", entry.RelPath, err))
}

func (m *Manager) beginFile(j *job, rel string) {
	m.mu.Lock()
	j.activeFiles[rel] = struct{}{}
	j.current = rel
	m.mu.Unlock()
}

func (m *Manager) endFile(j *job, rel string) {
	m.mu.Lock()
	delete(j.activeFiles, rel)
	if j.current == rel {
		j.current = ""
		for active := range j.activeFiles {
			j.current = active
			break
		}
	}
	m.mu.Unlock()
}

func (m *Manager) setJobError(j *job, msg string) {
	m.mu.Lock()
	j.lastErr = msg
	m.mu.Unlock()
}

func (m *Manager) finishJob(j *job, state JobState, errText string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	j.state = state
	j.finished = time.Now()
	j.current = ""
	j.activeFiles = nil
	if errText != "" {
		j.lastErr = errText
	}
	if j.started.IsZero() {
		j.started = j.finished
	}
	// Release references to the entry list and filesystem handles once done.
	if j.plan != nil {
		j.plan.Entries = nil
		j.plan.Conflicts = nil
		j.plan.SrcFS = nil
		j.plan.DstFS = nil
	}
	m.completed++
}

// CompletedCount returns the total number of jobs that have reached a terminal state.
func (m *Manager) CompletedCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.completed
}

// Snapshot returns all jobs in creation order.
func (m *Manager) Snapshot() []JobInfo {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]JobInfo, 0, len(m.jobs))
	now := time.Now()
	for _, j := range m.jobs {
		doneBytes := j.doneBytes.Load()
		skippedBytes := j.skippedBytes.Load()
		info := JobInfo{
			ID:          j.id,
			Direction:   j.plan.Direction,
			Host:        j.plan.Host,
			Source:      j.plan.SrcDir,
			Destination: j.plan.DstDir,
			State:       j.state,
			TotalFiles:  j.plan.TotalFiles,
			DoneFiles:   int(j.doneFiles.Load()),
			Failed:      int(j.failed.Load()),
			Skipped:     int(j.skipped.Load()),
			TotalBytes:  j.plan.TotalBytes,
			DoneBytes:   doneBytes,
			Current:     j.current,
			Error:       j.lastErr,
			Warnings:    append([]string(nil), j.plan.Warnings...),
		}
		if j.plan.TotalBytes > 0 {
			info.Percent = float64(doneBytes+skippedBytes) / float64(j.plan.TotalBytes) * 100
		} else if j.plan.TotalFiles > 0 {
			info.Percent = float64(info.DoneFiles) / float64(j.plan.TotalFiles) * 100
		}
		if info.Percent < 0 {
			info.Percent = 0
		}
		if info.Percent > 100 {
			info.Percent = 100
		}
		if info.State == JobDone {
			info.Percent = 100
		}

		start := j.started
		if !start.IsZero() {
			end := now
			if info.State != JobRunning && !j.finished.IsZero() {
				end = j.finished
			}
			elapsed := end.Sub(start).Seconds()
			if elapsed > 0 && doneBytes > 0 {
				info.SpeedBps = float64(doneBytes) / elapsed
			}
		}
		remaining := info.TotalBytes - (doneBytes + skippedBytes)
		if info.State == JobRunning && info.SpeedBps > 0 && remaining > 0 {
			info.ETA = time.Duration(float64(remaining) / info.SpeedBps * float64(time.Second))
		}
		out = append(out, info)
	}
	return out
}

func (m *Manager) ActiveCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	count := 0
	for _, j := range m.jobs {
		if j.state == JobQueued || j.state == JobRunning {
			count++
		}
	}
	return count
}

func (m *Manager) Cancel(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, j := range m.jobs {
		if j.id != id {
			continue
		}
		j.cancel()
		if j.state == JobQueued {
			j.state = JobCanceled
			j.finished = time.Now()
			m.completed++
		}
		return
	}
}

func (m *Manager) CancelAll() {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	for _, j := range m.jobs {
		j.cancel()
		if j.state == JobQueued {
			j.state = JobCanceled
			j.finished = now
			m.completed++
		}
	}
}

func (m *Manager) Close() {
	m.CancelAll()
	m.wg.Wait()
}

type concurrentReaderFrom interface {
	ReadFromWithConcurrency(r io.Reader, concurrency int) (int64, error)
}

type progressReader struct {
	ctx      context.Context
	r        io.Reader
	progress func(int64)
}

func (p *progressReader) Read(b []byte) (int, error) {
	if err := p.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := p.r.Read(b)
	if canceled := p.ctx.Err(); canceled != nil {
		return 0, canceled
	}
	if n > 0 && p.progress != nil {
		p.progress(int64(n))
	}
	return n, err
}

type progressWriter struct {
	ctx      context.Context
	w        io.Writer
	progress func(int64)
}

func (p *progressWriter) Write(b []byte) (int, error) {
	if err := p.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := p.w.Write(b)
	if n > 0 && p.progress != nil {
		p.progress(int64(n))
	}
	if err == nil && n != len(b) {
		return n, io.ErrShortWrite
	}
	return n, err
}

func copyWithProgress(ctx context.Context, dst io.Writer, src io.Reader, progress func(int64)) (int64, error) {
	// Prefer pkg/sftp's concurrent Write/Read pipelines when available.
	if rf, ok := dst.(concurrentReaderFrom); ok {
		return rf.ReadFromWithConcurrency(&progressReader{ctx: ctx, r: src, progress: progress}, 0)
	}
	if wt, ok := src.(io.WriterTo); ok {
		return wt.WriteTo(&progressWriter{ctx: ctx, w: dst, progress: progress})
	}
	buf := make([]byte, 128*1024)
	return io.CopyBuffer(&progressWriter{ctx: ctx, w: dst, progress: progress}, &progressReader{ctx: ctx, r: src}, buf)
}

func tempPath(fs vfs.FS, dir string) string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fs.Join(dir, fmt.Sprintf(".sshtui-%d.part", time.Now().UnixNano()))
	}
	return fs.Join(dir, ".sshtui-"+hex.EncodeToString(b[:])+".part")
}
