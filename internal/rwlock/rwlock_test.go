// internal/rwlock/rwlock_test.go
package rwlock_test

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/config"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"

	"github.com/cloud-gov/concourse-rwlock-resource/internal/gitstore"
	"github.com/cloud-gov/concourse-rwlock-resource/internal/rwlock"
)

type harness struct {
	remote string
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	// Create an on-disk remote
	dir := t.TempDir()
	remote := filepath.Join(dir, "remote-dir")
	_, err := git.PlainInit(remote, false /* bare */)
	if err != nil {
		t.Fatalf("init remote: %v", err)
	}
	// seedRemoteMain(t, remote)
	return &harness{remote: remote}
}

// seedRemoteMain creates an initial commit on branch "main" in the bare remote so clones/finds a valid branch and PullRebase() can fetch.
func seedRemoteMain(t *testing.T, remotePath string) {
	t.Helper()
	wd := t.TempDir()
	repo, err := git.PlainInit(wd, false)
	if err != nil {
		t.Fatalf("seed init: %v", err)
	}
	wt, _ := repo.Worktree()
	// create and checkout main before first commit
	if err := wt.Checkout(&git.CheckoutOptions{Branch: plumbing.NewBranchReferenceName("main"), Create: true}); err != nil {
		t.Fatalf("checkout main: %v", err)
	}
	// write a file
	if err := os.MkdirAll(filepath.Join(wd, ".init"), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(wd, ".init", "created"), []byte(time.Now().Format(time.RFC3339)), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	_, _ = wt.Add(".")
	if _, err := wt.Commit("seed", &git.CommitOptions{Author: &object.Signature{Name: "seed", Email: "seed@example", When: time.Now()}}); err != nil {
		t.Fatalf("commit seed: %v", err)
	}
	_, _ = repo.CreateRemote(&config.RemoteConfig{Name: "origin", URLs: []string{remotePath}})
	if err := repo.Push(&git.PushOptions{RefSpecs: []config.RefSpec{"refs/heads/main:refs/heads/main"}}); err != nil {
		t.Fatalf("push seed: %v", err)
	}
}

func (h *harness) manager(t *testing.T) *rwlock.Manager {
	t.Helper()
	wd := t.TempDir()
	s, err := gitstore.CloneOrInit(wd, gitstore.Options{
		URI:          h.remote,
		Branch:       "master",
		PathPrefix:   "",
		GitUserName:  "test",
		GitUserEmail: "test@example",
		Depth:        1,
	}, gitstore.Auth{})
	if err != nil {
		t.Fatalf("clone/init: %v", err)
	}
	return rwlock.NewManager(s)
}

func d(s string) time.Duration { d, _ := time.ParseDuration(s); return d }

func TestAcquireRead_NoWriter_NoQueue(t *testing.T) {
	h := newHarness(t)
	mgr := h.manager(t)
	if err := mgr.AcquireRead("db", "r1", d("2s"), d("20ms")); err != nil {
		t.Fatalf("read acquire failed: %v", err)
	}
	// cleanup
	if err := mgr.Release("db", rwlock.Read, "r1"); err != nil {
		t.Fatalf("release: %v", err)
	}
}

func TestMultipleReadersAllowed_WhenNoWritersQueued(t *testing.T) {
	h := newHarness(t)
	m1 := h.manager(t)
	m2 := h.manager(t)
	if err := m1.AcquireRead("db", "r1", d("2s"), d("20ms")); err != nil {
		t.Fatal(err)
	}
	if err := m2.AcquireRead("db", "r2", d("2s"), d("20ms")); err != nil {
		t.Fatal(err)
	}
	_ = m1.Release("db", rwlock.Read, "r1")
	_ = m2.Release("db", rwlock.Read, "r2")
}

func TestWriterBlocksNewReaders_WhenQueued(t *testing.T) {
	h := newHarness(t)
	mr := h.manager(t)
	mw := h.manager(t)

	// Existing reader gets in first
	if err := mr.AcquireRead("db", "r1", d("2s"), d("20ms")); err != nil {
		t.Fatal(err)
	}

	// Writer queues while reader active
	doneW := make(chan error, 1)
	go func() { doneW <- mw.AcquireWrite("db", "w1", d("3s"), d("20ms")) }()
	// Give it a moment to enqueue
	time.Sleep(100 * time.Millisecond)

	// New reader should be blocked because a writer is queued
	m2 := h.manager(t)
	if err := m2.AcquireRead("db", "r2", d("300ms"), d("20ms")); err == nil {
		t.Fatalf("reader r2 should time out while writer queued")
	}

	// Releasing r1 should allow writer to acquire
	_ = mr.Release("db", rwlock.Read, "r1")
	if err := <-doneW; err != nil {
		t.Fatalf("writer failed to acquire after readers left: %v", err)
	}
	_ = mw.Release("db", rwlock.Write, "w1")
}

func TestWriterFIFOOrder(t *testing.T) {
	h := newHarness(t)
	w1 := h.manager(t)
	w2 := h.manager(t)

	done1 := make(chan error, 1)
	done2 := make(chan error, 1)
	go func() { done1 <- w1.AcquireWrite("db", "w1", d("3s"), d("20ms")) }()
	// Ensure w1 enqueues first
	time.Sleep(50 * time.Millisecond)
	go func() { done2 <- w2.AcquireWrite("db", "w2", d("3s"), d("20ms")) }()

	if err := <-done1; err != nil {
		t.Fatalf("w1 should acquire first: %v", err)
	}
	// At this point w2 must still be waiting
	select {
	case err := <-done2:
		if err == nil {
			t.Fatalf("w2 acquired before w1 released")
		}
	default:
		// ok: still blocked
	}
	_ = w1.Release("db", rwlock.Write, "w1")
	if err := <-done2; err != nil {
		t.Fatalf("w2 should acquire after w1 release: %v", err)
	}
	_ = w2.Release("db", rwlock.Write, "w2")
}

func TestConcurrentReadersThenWriterThenMoreReaders(t *testing.T) {
	h := newHarness(t)
	m1 := h.manager(t)
	m2 := h.manager(t)
	mw := h.manager(t)

	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); _ = m1.AcquireRead("db", "r1", d("2s"), d("20ms")) }()
	go func() { defer wg.Done(); _ = m2.AcquireRead("db", "r2", d("2s"), d("20ms")) }()
	wg.Wait()

	// queue writer
	doneW := make(chan error, 1)
	go func() { doneW <- mw.AcquireWrite("db", "w1", d("5s"), d("20ms")) }()
	time.Sleep(100 * time.Millisecond)

	// a new reader should be blocked now
	mr3 := h.manager(t)
	if err := mr3.AcquireRead("db", "r3", d("300ms"), d("20ms")); err == nil {
		t.Fatal("r3 should not acquire while writer queued")
	}

	// release readers -> writer should get it
	_ = m1.Release("db", rwlock.Read, "r1")
	_ = m2.Release("db", rwlock.Read, "r2")
	if err := <-doneW; err != nil {
		t.Fatalf("writer failed to acquire: %v", err)
	}
	_ = mw.Release("db", rwlock.Write, "w1")

	// now r3 can acquire
	if err := mr3.AcquireRead("db", "r3", d("2s"), d("20ms")); err != nil {
		t.Fatalf("r3 should acquire after writer: %v", err)
	}
	_ = mr3.Release("db", rwlock.Read, "r3")
}

func TestReleaseIdempotent(t *testing.T) {
	h := newHarness(t)
	m := h.manager(t)
	// releasing non-existent tokens should not error
	if err := m.Release("db", rwlock.Read, "nope"); err != nil {
		t.Fatal(err)
	}
	if err := m.Release("db", rwlock.Write, "nope"); err != nil {
		t.Fatal(err)
	}
}
