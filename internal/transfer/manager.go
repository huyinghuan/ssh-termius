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
	writing   map[writeTarget]*job
	wg        sync.WaitGroup
}

type writeTarget struct {
	kind string
	path string
}

func (key writeTarget) pendingError() error {
	return fmt.Errorf("write to %s still pending, retry after it finishes", key.path)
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

	doneFiles    int
	failed       int
	skipped      int
	doneBytes    atomic.Int64
	skippedBytes int64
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

// NewManagerWithOptions controls concurrency and staging of new local files.
// Remote destinations and overwrites always use a temporary file.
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
		writing: make(map[writeTarget]*job),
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
	// SFTP calls (even Lstat and Close) can block until the session closes.
	// Give all workers a single grace period. Keep ownership of the plan and
	// file handles in the workers until cleanup actually finishes.
	if len(j.plan.Entries) > 0 && (j.plan.SrcFS.Kind() == "remote" || j.plan.DstFS.Kind() == "remote") {
		done := make(chan struct{})
		m.wg.Go(func() {
			defer close(done)
			m.transferEntries(j)
		})
		select {
		case <-done:
		case <-j.ctx.Done():
			select {
			case <-done:
			case <-time.After(300 * time.Millisecond):
			}
		}
	} else {
		m.transferEntries(j)
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	switch {
	case j.ctx.Err() != nil:
		j.state = JobCanceled
	case j.failed > 0 || j.lastErr != "":
		j.state = JobFailed
	default:
		j.state = JobDone
	}
	j.finished = time.Now()
	j.current = ""
	m.completed++
}

func (j *job) releasePlan() {
	j.plan.Entries = nil
	j.plan.Conflicts = nil
	j.plan.SrcFS = nil
	j.plan.DstFS = nil
	j.reserved = nil
	j.activeFiles = nil
}

type fileOutcome int

const (
	fileCopied fileOutcome = iota
	fileSkipped
	fileFailed
)

// Check every ancestor even if a plan omits an intermediate directory.
func blockedBy(rel string, blocked map[string]fileOutcome) (fileOutcome, bool) {
	if len(blocked) > 0 {
		for dir := path.Dir(rel); dir != "." && dir != "/"; dir = path.Dir(dir) {
			if reason, ok := blocked[dir]; ok {
				return reason, true
			}
		}
	}
	return 0, false
}

func (m *Manager) transferEntries(j *job) {
	defer j.releasePlan()
	plan := j.plan
	blockedDirs := make(map[string]fileOutcome)
	dirRenames := make(map[string]string)

	// Create directories first. Existing directories merge; non-directory
	// collisions follow the conflict policy.
	for _, entry := range plan.Entries {
		if !entry.IsDir {
			continue
		}
		if j.ctx.Err() != nil {
			return
		}
		if _, blocked := blockedBy(entry.RelPath, blockedDirs); blocked {
			continue
		}
		skip, err := j.prepareDirectory(entry, dirRenames)
		// Propagate the reason to descendants without traversing a rejected
		// directory or replacing the original mkdir error with child errors.
		if err != nil {
			blockedDirs[entry.RelPath] = fileFailed
			m.mu.Lock()
			if j.ctx.Err() == nil {
				j.lastErr = fmt.Sprintf("mkdir %s: %v", entry.RelPath, err)
			}
			m.mu.Unlock()
		} else if skip {
			blockedDirs[entry.RelPath] = fileSkipped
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
		if j.ctx.Err() != nil {
			break
		}
		if outcome, blocked := blockedBy(entry.RelPath, blockedDirs); blocked {
			m.finishFile(j, entry, outcome, nil)
			continue
		}
		if mappedRel := applyDirRenames(entry.RelPath, dirRenames); mappedRel != entry.RelPath {
			entry.RelPath = mappedRel
			entry.DstPath = plan.DstFS.Join(plan.DstDir, mappedRel)
		}
		select {
		case tasks <- entry:
		case <-j.ctx.Done():
		}
	}
	close(tasks)
	wg.Wait()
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
	mode := entry.Mode.Perm()
	if mode == 0 {
		mode = 0o755
	}
	return false, dst.Mkdir(j.ctx, target, mode)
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
	if err := m.beginFile(j, entry); err != nil {
		m.finishFile(j, entry, fileFailed, err)
		return
	}
	defer m.endFile(j, entry.RelPath)

	dst, err := j.resolveDestination(entry)
	if err == nil {
		if dst.skip || (sameFilesystem(j.plan.SrcFS, j.plan.DstFS) && cleanPOSIX(entry.SrcPath) == cleanPOSIX(dst.path)) {
			m.finishFile(j, entry, fileSkipped, nil)
			return
		}
		err = m.copyFile(j, entry, dst)
	}
	if err != nil {
		m.finishFile(j, entry, fileFailed, err)
		return
	}
	m.finishFile(j, entry, fileCopied, nil)
}

type destination struct {
	path    string
	skip    bool
	replace bool
}

func (j *job) resolveDestination(entry Entry) (destination, error) {
	j.reserveMu.Lock()
	defer j.reserveMu.Unlock()

	if err := j.ctx.Err(); err != nil {
		return destination{}, err
	}
	dst := destination{path: entry.DstPath}
	info, err := j.plan.DstFS.Lstat(j.ctx, dst.path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return destination{}, err
	}
	if err == nil && info.IsDir && !info.IsSymlink {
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

// An already dispatched rename cannot be recalled. Reserve the final path
// until the result is known, even if cancellation releases the queue.
// Two SSH aliases may refer to the same server.
func (m *Manager) claimTarget(j *job, name string) (func(), error) {
	key := writeTarget{j.plan.DstFS.Kind(), cleanPOSIX(name)}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := j.ctx.Err(); err != nil {
		return nil, err
	}
	if m.writing[key] != nil {
		return nil, key.pendingError()
	}
	m.writing[key] = j
	return func() {
		m.mu.Lock()
		delete(m.writing, key)
		m.mu.Unlock()
	}, nil
}

func (m *Manager) copyFile(j *job, entry Entry, dst destination) error {
	ctx, fs := j.ctx, j.plan.DstFS
	src, err := j.plan.SrcFS.Open(ctx, entry.SrcPath)
	if err != nil {
		return err
	}
	// A late remote cleanup must only ever remove this transfer's private file.
	target := dst.path
	if m.atomic || dst.replace || fs.Kind() == "remote" {
		target = tempPath(fs, fs.Parent(dst.path))
	} else {
		release, err := m.claimTarget(j, dst.path)
		if err != nil {
			_ = src.Close()
			return err
		}
		defer release()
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
	committed := false
	cleanup := sync.OnceFunc(func() { _ = fs.Remove(context.Background(), target) })
	defer func() {
		if !committed {
			cleanup()
		}
	}()

	if err := j.streamAndClose(src, out, entry.Size, cleanup); err != nil {
		return err
	}
	info, err := fs.Lstat(ctx, target)
	if err != nil {
		return err
	}
	if info.IsSymlink || !info.Mode.IsRegular() {
		return fmt.Errorf("destination verification failed: %s is not a regular file", target)
	}
	if info.Size != entry.Size {
		return fmt.Errorf("destination verification failed: got %d bytes, expected %d", info.Size, entry.Size)
	}
	if target != dst.path {
		release, err := m.claimTarget(j, dst.path)
		if err != nil {
			return err
		}
		defer release()
		if err := fs.Rename(ctx, target, dst.path); err != nil {
			return err
		}
	}
	committed = true
	return nil
}

func (j *job) streamAndClose(src io.ReadCloser, dst io.WriteCloser, expected int64, cleanup func()) error {
	ctx := j.ctx
	closeSrc := sync.OnceFunc(func() { _ = src.Close() })
	closeDst := sync.OnceValue(func() error {
		err := dst.Close()
		// A remote read can remain blocked after the local writer closes.
		// Remove partial downloads now and never unlink that path again.
		if ctx.Err() != nil && j.plan.DstFS.Kind() == "local" {
			cleanup()
		}
		return err
	})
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

func (m *Manager) finishFile(j *job, entry Entry, outcome fileOutcome, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if j.ctx.Err() != nil {
		return
	}
	j.doneFiles++
	switch outcome {
	case fileSkipped:
		j.skipped++
		j.skippedBytes += entry.Size
	case fileFailed:
		j.failed++
		if err != nil {
			j.lastErr = fmt.Sprintf("%s: %v", entry.RelPath, err)
		}
	}
}

func (m *Manager) beginFile(j *job, entry Entry) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := j.ctx.Err(); err != nil {
		return err
	}
	// A previous job may still be renaming a file. Don't issue another
	// request to the stalled server or make a decision on stale metadata.
	key := writeTarget{j.plan.DstFS.Kind(), cleanPOSIX(entry.DstPath)}
	if owner := m.writing[key]; owner != nil && owner != j {
		return key.pendingError()
	}
	j.activeFiles[entry.RelPath] = struct{}{}
	j.current = entry.RelPath
	return nil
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
		skippedBytes := j.skippedBytes
		info := JobInfo{
			ID:          j.id,
			Direction:   j.plan.Direction,
			Host:        j.plan.Host,
			Source:      j.plan.SrcDir,
			Destination: j.plan.DstDir,
			State:       j.state,
			TotalFiles:  j.plan.TotalFiles,
			DoneFiles:   j.doneFiles,
			Failed:      j.failed,
			Skipped:     j.skipped,
			TotalBytes:  j.plan.TotalBytes,
			DoneBytes:   doneBytes,
			Current:     j.current,
			Error:       j.lastErr,
			Warnings:    append([]string(nil), j.plan.Warnings...),
		}
		if j.plan.TotalBytes > 0 {
			info.Percent = float64(doneBytes+skippedBytes) / float64(j.plan.TotalBytes) * 100
		} else if j.plan.TotalFiles > 0 {
			info.Percent = float64(info.DoneFiles-info.Failed) / float64(j.plan.TotalFiles) * 100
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
			j.releasePlan()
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
			j.releasePlan()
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
