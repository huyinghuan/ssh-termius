package transfer

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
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

	mu      sync.Mutex
	jobs    []*job
	running bool
	seq     int
	wg      sync.WaitGroup
}

type job struct {
	id     string
	plan   *Plan
	policy Policy
	ctx    context.Context
	cancel context.CancelFunc

	state    JobState
	started  time.Time
	finished time.Time
	current  string
	lastErr  string

	doneFiles atomic.Int64
	failed    atomic.Int64
	skipped   atomic.Int64
	doneBytes atomic.Int64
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
	if workers < 1 {
		workers = 1
	}
	if workers > 4 {
		workers = 4
	}
	return &Manager{workers: workers}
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
	j := &job{
		plan:   plan,
		policy: policy,
		ctx:    ctx,
		cancel: cancel,
		state:  JobQueued,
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

	// Create directories first. Existing directories merge.
	for _, entry := range plan.Entries {
		if !entry.IsDir {
			continue
		}
		if err := j.ctx.Err(); err != nil {
			m.finishJob(j, JobCanceled, "")
			return
		}
		mode := entry.Mode
		if mode == 0 {
			mode = 0o755
		}
		if err := plan.DstFS.MkdirAll(j.ctx, entry.DstPath, mode.Perm()); err != nil {
			m.setJobError(j, fmt.Sprintf("mkdir %s: %v", entry.DstPath, err))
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

func (m *Manager) copyEntry(j *job, entry Entry) {
	m.setCurrent(j, entry.RelPath)
	defer m.setCurrent(j, "")

	dstPath := entry.DstPath
	if info, err := j.plan.DstFS.Lstat(j.ctx, dstPath); err == nil {
		if info.IsDir {
			m.recordFailure(j, entry, fmt.Errorf("destination is a directory"))
			return
		}
		switch j.policy {
		case PolicySkip:
			j.skipped.Add(1)
			j.doneFiles.Add(1)
			j.doneBytes.Add(entry.Size)
			return
		case PolicyRename:
			renamed, err := uniqueDestination(j.ctx, j.plan.DstFS, dstPath)
			if err != nil {
				m.recordFailure(j, entry, err)
				return
			}
			dstPath = renamed
		case PolicyOverwrite:
			// Atomic temp + rename below.
		case PolicyAsk:
			m.recordFailure(j, entry, errors.New("destination exists and conflict policy is ask"))
			return
		}
	}

	parent := j.plan.DstFS.Parent(dstPath)
	if err := j.plan.DstFS.MkdirAll(j.ctx, parent, 0o755); err != nil {
		m.recordFailure(j, entry, err)
		return
	}
	temp := tempPath(j.plan.DstFS, parent)

	src, err := j.plan.SrcFS.Open(j.ctx, entry.SrcPath)
	if err != nil {
		m.recordFailure(j, entry, err)
		return
	}
	defer src.Close()

	mode := entry.Mode
	if mode == 0 {
		mode = 0o644
	}
	dst, err := j.plan.DstFS.Create(j.ctx, temp, mode.Perm())
	if err != nil {
		m.recordFailure(j, entry, err)
		return
	}

	copyErr := copyWithProgress(j.ctx, dst, src, func(n int64) {
		j.doneBytes.Add(n)
	})
	closeErr := dst.Close()
	if copyErr != nil || closeErr != nil {
		_ = j.plan.DstFS.Remove(context.Background(), temp)
		if copyErr == nil {
			copyErr = closeErr
		}
		m.recordFailure(j, entry, copyErr)
		return
	}

	if err := j.plan.DstFS.Rename(j.ctx, temp, dstPath); err != nil {
		_ = j.plan.DstFS.Remove(context.Background(), temp)
		m.recordFailure(j, entry, err)
		return
	}

	if info, err := j.plan.DstFS.Lstat(j.ctx, dstPath); err != nil {
		m.recordFailure(j, entry, err)
		return
	} else if info.Size != entry.Size {
		m.recordFailure(j, entry, fmt.Errorf("size mismatch: got %d, want %d", info.Size, entry.Size))
		return
	}

	j.doneFiles.Add(1)
}

func (m *Manager) recordFailure(j *job, entry Entry, err error) {
	j.failed.Add(1)
	j.doneFiles.Add(1)
	m.setJobError(j, fmt.Sprintf("%s: %v", entry.RelPath, err))
}

func (m *Manager) setCurrent(j *job, current string) {
	m.mu.Lock()
	j.current = current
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
	if errText != "" {
		j.lastErr = errText
	}
	if j.started.IsZero() {
		j.started = j.finished
	}
}

// Snapshot returns all jobs in creation order.
func (m *Manager) Snapshot() []JobInfo {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]JobInfo, 0, len(m.jobs))
	now := time.Now()
	for _, j := range m.jobs {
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
			DoneBytes:   j.doneBytes.Load(),
			Current:     j.current,
			Error:       j.lastErr,
			Warnings:    append([]string(nil), j.plan.Warnings...),
		}
		if j.plan.TotalBytes > 0 {
			info.Percent = float64(info.DoneBytes) / float64(j.plan.TotalBytes) * 100
		} else if j.plan.TotalFiles > 0 {
			info.Percent = float64(info.DoneFiles) / float64(j.plan.TotalFiles) * 100
		}
		if info.State == JobDone {
			info.Percent = 100
		}
		start := j.started
		if start.IsZero() {
			start = now
		}
		elapsed := now.Sub(start).Seconds()
		if elapsed > 0 {
			info.SpeedBps = float64(info.DoneBytes) / elapsed
		}
		if info.SpeedBps > 0 && info.TotalBytes > info.DoneBytes {
			info.ETA = time.Duration(float64(info.TotalBytes-info.DoneBytes)/info.SpeedBps) * time.Second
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
		}
	}
}

func (m *Manager) Close() {
	m.CancelAll()
	m.wg.Wait()
}

func copyWithProgress(ctx context.Context, dst io.Writer, src io.Reader, progress func(int64)) error {
	buf := make([]byte, 128*1024)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, readErr := src.Read(buf)
		if n > 0 {
			if _, writeErr := dst.Write(buf[:n]); writeErr != nil {
				return writeErr
			}
			progress(int64(n))
		}
		if readErr == io.EOF {
			return nil
		}
		if readErr != nil {
			return readErr
		}
	}
}

func uniqueDestination(ctx context.Context, fs vfs.FS, dst string) (string, error) {
	parent := fs.Parent(dst)
	base := fs.Base(dst)
	ext := path.Ext(base)
	stem := strings.TrimSuffix(base, ext)
	for i := 1; i < 1000; i++ {
		candidate := fs.Join(parent, fmt.Sprintf("%s (%d)%s", stem, i, ext))
		if _, err := fs.Lstat(ctx, candidate); err != nil {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("cannot find free name for %s", dst)
}

func tempPath(fs vfs.FS, dir string) string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fs.Join(dir, fmt.Sprintf(".sshtui-%d.part", time.Now().UnixNano()))
	}
	return fs.Join(dir, ".sshtui-"+hex.EncodeToString(b[:])+".part")
}
