package gitstore

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/config"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/go-git/go-git/v5/plumbing/transport"
	httpt "github.com/go-git/go-git/v5/plumbing/transport/http"
	ssht "github.com/go-git/go-git/v5/plumbing/transport/ssh"
)

type Auth struct {
	// Exactly one of SSHPrivateKey or (Username+Password) should be set.
	SSHPrivateKey string
	SSHUser       string // usually "git"
	Username      string
	Password      string
}

type Options struct {
	URI          string
	Branch       string
	PathPrefix   string // optional subdir inside repo
	GitUserName  string
	GitUserEmail string
	Depth        int
}

type Store struct {
	Repo   *git.Repository
	Work   *git.Worktree
	Auth   transport.AuthMethod
	Branch plumbing.ReferenceName
	Root   string // local path
	Path   string // local path to PathPrefix
	Conf   Options
}

func authFrom(a Auth) (transport.AuthMethod, error) {
	if a.SSHPrivateKey != "" {
		user := a.SSHUser
		if user == "" {
			user = "git"
		}
		pk := []byte(a.SSHPrivateKey)
		auth, err := ssht.NewPublicKeys(user, pk, "")
		if err != nil {
			return nil, err
		}
		// auth.HostKeyCallback = ssht.InsecureIgnoreHostKey()
		return auth, nil
	}
	if a.Username != "" || a.Password != "" {
		return &httpt.BasicAuth{Username: a.Username, Password: a.Password}, nil
	}
	return nil, nil
}

func CloneOrInit(tmpDir string, opt Options, a Auth) (*Store, error) {
	if opt.Branch == "" {
		opt.Branch = "main"
	}
	if opt.GitUserName == "" {
		opt.GitUserName = "concourse-rwlock"
	}
	if opt.GitUserEmail == "" {
		opt.GitUserEmail = "ci@rwlock.local"
	}
	if opt.Depth <= 0 {
		opt.Depth = 1
	}

	auth, err := authFrom(a)
	if err != nil {
		return nil, err
	}

	root := filepath.Clean(tmpDir)
	repo, err := git.PlainClone(root, false, &git.CloneOptions{
		URL:               opt.URI,
		ReferenceName:     plumbing.NewBranchReferenceName(opt.Branch),
		SingleBranch:      true,
		Depth:             opt.Depth,
		Auth:              auth,
		RecurseSubmodules: git.NoRecurseSubmodules,
	})
	if err != nil {
		if !errors.Is(err, transport.ErrAuthorizationFailed) && strings.Contains(err.Error(), "remote repository is empty") {
			// Fresh repo: init local, create first commit, push.
			repo, err = git.PlainInit(root, false)
			if err != nil {
				return nil, err
			}
			wt, _ := repo.Worktree()
			if err := os.MkdirAll(filepath.Join(root, ".init"), 0o755); err != nil {
				return nil, err
			}
			if err := os.WriteFile(filepath.Join(root, ".init", "created"), []byte(time.Now().Format(time.RFC3339)), 0o644); err != nil {
				return nil, err
			}
			_, _ = wt.Add(".")
			_, _ = wt.Commit("init branch", &git.CommitOptions{Author: &object.Signature{Name: opt.GitUserName, Email: opt.GitUserEmail, When: time.Now()}})
			// add remote + push
			_, _ = repo.CreateRemote(&config.RemoteConfig{Name: "origin", URLs: []string{opt.URI}})
			if err := repo.Push(&git.PushOptions{Auth: auth}); err != nil {
				return nil, err
			}
			// create branch ref
			_ = repo.Storer.SetReference(plumbing.NewSymbolicReference(plumbing.HEAD, plumbing.NewBranchReferenceName(opt.Branch)))
		} else if strings.Contains(err.Error(), "reference not found") || strings.Contains(err.Error(), "couldn't find remote ref") {
			// Repo exists but branch is missing -> fall back to clone default + create branch
			repo, err = git.PlainClone(root, false, &git.CloneOptions{URL: opt.URI, Auth: auth})
			if err != nil {
				return nil, err
			}
			wt, _ := repo.Worktree()
			_ = wt.Checkout(&git.CheckoutOptions{Branch: plumbing.NewBranchReferenceName(opt.Branch), Create: true})
			_, _ = wt.Commit("init branch", &git.CommitOptions{Author: &object.Signature{Name: opt.GitUserName, Email: opt.GitUserEmail, When: time.Now()}})
			if err := repo.Push(&git.PushOptions{Auth: auth}); err != nil {
				return nil, err
			}
		} else {
			return nil, err
		}
	}

	wt, err := repo.Worktree()
	if err != nil {
		return nil, err
	}
	_ = wt.Checkout(&git.CheckoutOptions{Branch: plumbing.NewBranchReferenceName(opt.Branch)})

	// ensure user config

	cfg := config.NewConfig()
	cfg.User.Name = opt.GitUserName
	cfg.User.Email = opt.GitUserEmail
	_ = repo.Storer.SetConfig(cfg)

	prefix := filepath.Clean(root)
	if opt.PathPrefix != "" && opt.PathPrefix != "." {
		prefix = filepath.Join(root, opt.PathPrefix)
		_ = os.MkdirAll(prefix, 0o755)
	}

	return &Store{Repo: repo, Work: wt, Auth: auth, Branch: plumbing.NewBranchReferenceName(opt.Branch), Root: root, Path: prefix, Conf: opt}, nil
}

func (s *Store) PullRebase() error {
	// emulate: fetch + reset --hard + rebase when needed
	if err := s.Repo.Fetch(&git.FetchOptions{Auth: s.Auth, RefSpecs: []config.RefSpec{"+refs/heads/*:refs/remotes/origin/*"}, Force: true, Depth: s.Conf.Depth}); err != nil && !errors.Is(err, git.NoErrAlreadyUpToDate) {
		return err
	}
	// hard reset to origin/<branch>
	refName := plumbing.NewRemoteReferenceName("origin", s.Branch.Short())
	ref, err := s.Repo.Reference(refName, true)
	if err != nil {
		return err
	}
	return s.Work.Reset(&git.ResetOptions{Mode: git.HardReset, Commit: ref.Hash()})
}

func (s *Store) CommitAndPush(msg string) error {
	_, err := s.Work.Commit(msg, &git.CommitOptions{Author: &object.Signature{Name: s.Conf.GitUserName, Email: s.Conf.GitUserEmail, When: time.Now()}})
	if err != nil {
		return err
	}
	return s.Repo.Push(&git.PushOptions{Auth: s.Auth})
}

func (s *Store) Add(path string, data []byte) error {
	full := filepath.Join(s.Path, path)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(full, data, 0o644); err != nil {
		return err
	}
	_, err := s.Work.Add(filepath.ToSlash(filepath.Join(s.relBase(), path)))
	return err
}

func (s *Store) Remove(path string) error {
	full := filepath.Join(s.Path, path)
	if _, err := os.Stat(full); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err := os.Remove(full); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	_, err := s.Work.Remove(filepath.ToSlash(filepath.Join(s.relBase(), path)))
	return err
}

func (s *Store) Exists(path string) bool {
	_, err := os.Stat(filepath.Join(s.Path, path))
	return err == nil
}

func (s *Store) ReadDir(path string) ([]string, error) {
	full := filepath.Join(s.Path, path)
	ents, err := os.ReadDir(full)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return []string{}, nil
		}
		return nil, err
	}
	n := make([]string, 0, len(ents))
	for _, e := range ents {
		if e.IsDir() {
			continue
		}
		n = append(n, e.Name())
	}
	return n, nil
}

func (s *Store) relBase() string {
	if rel, err := filepath.Rel(s.Root, s.Path); err == nil {
		return rel
	}
	return "."
}

func (s *Store) PathJoin(parts ...string) string { return filepath.Join(parts...) }

func (s *Store) WriteOnce(path string, content string) error {
	return s.Add(path, []byte(content))
}

func (s *Store) EnsureDirs(paths ...string) error {
	for _, p := range paths {
		if err := os.MkdirAll(filepath.Join(s.Path, p), 0o755); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) CurrentHEAD() (string, error) {
	head, err := s.Repo.Head()
	if err != nil {
		return "", err
	}
	return head.Hash().String(), nil
}

func (s *Store) FileBytes(path string) ([]byte, error) {
	return os.ReadFile(filepath.Join(s.Path, path))
}

func (s *Store) ReplaceFile(path string, f func([]byte) ([]byte, error)) error {
	p := filepath.Join(s.Path, path)
	b, _ := os.ReadFile(p)
	nb, err := f(b)
	if err != nil {
		return err
	}
	if bytes.Equal(b, nb) {
		return nil
	}
	return os.WriteFile(p, nb, 0o644)
}

func (s *Store) WithRetry(op func() error) error {
	// simple rebase-push retry loop
	for i := 0; i < 30; i++ {
		if err := op(); err == nil {
			return nil
		}
		if err := s.PullRebase(); err != nil {
			return err
		}
		time.Sleep(200 * time.Millisecond)
	}
	return fmt.Errorf("git retry limit reached")
}
