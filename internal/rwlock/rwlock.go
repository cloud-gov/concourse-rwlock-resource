package rwlock

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/cloud-gov/concourse-rwlock-resource/internal/gitstore"
	"github.com/google/uuid"
)

type Mode string

const (
	Read  Mode = "read"
	Write Mode = "write"
)

type Manager struct{ S *gitstore.Store }

func NewManager(s *gitstore.Store) *Manager { return &Manager{S: s} }

func lockPaths(lock string) (writer string, readers string, queue string) {
	base := filepath.Join("locks", lock)
	return filepath.Join(base, "writer"), filepath.Join(base, "readers"), filepath.Join(base, "queue")
}

func (m *Manager) AcquireRead(lock, id string, timeout, poll time.Duration) error {
	if id == "" {
		id = "reader-" + uuid.NewString()
	}
	writer, readers, queue := lockPaths(lock)
	deadline := time.Now().Add(timeout)

	if err := m.S.EnsureDirs(readers, queue); err != nil {
		return err
	}

	for {
		// fast-path condition: no writer and queue empty
		if !m.S.Exists(writer) {
			q, err := m.S.ReadDir(queue)
			if err != nil {
				return err
			}
			if len(q) == 0 {
				// try to add reader token
				op := func() error {
					if err := m.S.PullRebase(); err != nil {
						return err
					}
					if m.S.Exists(writer) {
						return fmt.Errorf("writer present")
					}
					if q2, _ := m.S.ReadDir(queue); len(q2) != 0 {
						return fmt.Errorf("writer queued")
					}
					if err := m.S.WriteOnce(filepath.Join(readers, id), time.Now().Format(time.RFC3339)); err != nil {
						return err
					}
					if err := m.S.CommitAndPush("acquire read " + lock + " (" + id + ")"); err != nil {
						return err
					}
					return nil
				}
				if err := m.S.WithRetry(op); err == nil {
					return nil
				}
			}
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("timeout acquiring read %s as %s", lock, id)
		}
		time.Sleep(poll)
	}
}

func (m *Manager) AcquireWrite(lock, id string, timeout, poll time.Duration) error {
	if id == "" {
		id = "writer-" + uuid.NewString()
	}
	writer, readers, queue := lockPaths(lock)
	deadline := time.Now().Add(timeout)
	if err := m.S.EnsureDirs(readers, queue); err != nil {
		return err
	}

	// enqueue (idempotent)
	ticket := fmt.Sprintf("%d__%s", time.Now().UnixNano(), id)
	if !m.S.Exists(filepath.Join(queue, ticket)) {
		_ = m.S.WithRetry(func() error {
			if err := m.S.PullRebase(); err != nil {
				return err
			}
			if m.S.Exists(filepath.Join(queue, ticket)) {
				return nil
			}
			if err := m.S.WriteOnce(filepath.Join(queue, ticket), time.Now().Format(time.RFC3339)); err != nil {
				return err
			}
			return m.S.CommitAndPush("enqueue writer " + lock + " (" + id + ")")
		})
	}

	for {
		if err := m.S.PullRebase(); err != nil {
			return err
		}
		// are we at head?
		qs, err := m.S.ReadDir(queue)
		if err != nil {
			return err
		}
		sort.Strings(qs)
		if len(qs) > 0 && strings.HasSuffix(qs[0], "__"+id) {
			// can we claim? need no writer and no readers
			if !m.S.Exists(writer) {
				rs, _ := m.S.ReadDir(readers)
				if len(rs) == 0 {
					op := func() error {
						if err := m.S.PullRebase(); err != nil {
							return err
						}
						if m.S.Exists(writer) {
							return fmt.Errorf("writer present")
						}
						if rs2, _ := m.S.ReadDir(readers); len(rs2) != 0 {
							return fmt.Errorf("readers present")
						}
						// claim writer and remove our ticket
						if err := m.S.WriteOnce(writer, id); err != nil {
							return err
						}
						if err := m.S.Remove(filepath.Join(queue, qs[0])); err != nil {
							return err
						}
						return m.S.CommitAndPush("acquire write " + lock + " (" + id + ")")
					}
					if err := m.S.WithRetry(op); err == nil {
						return nil
					}
				}
			}
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("timeout acquiring write %s as %s", lock, id)
		}
		time.Sleep(poll)
	}
}

func (m *Manager) Release(lock string, mode Mode, id string) error {
	writer, readers, queue := lockPaths(lock)
	op := func() error {
		if err := m.S.PullRebase(); err != nil {
			return err
		}
		switch mode {
		case Read:
			_ = m.S.Remove(filepath.Join(readers, id))
			return m.S.CommitAndPush("release read " + lock + " (" + id + ")")
		case Write:
			_ = m.S.Remove(writer)
			// best-effort: remove any leftover tickets for this id
			qs, _ := m.S.ReadDir(queue)
			for _, q := range qs {
				if strings.HasSuffix(q, "__"+id) {
					_ = m.S.Remove(filepath.Join(queue, q))
				}
			}
			return m.S.CommitAndPush("release write " + lock + " (" + id + ")")
		default:
			return fmt.Errorf("unknown mode: %s", mode)
		}
	}
	return m.S.WithRetry(op)
}
