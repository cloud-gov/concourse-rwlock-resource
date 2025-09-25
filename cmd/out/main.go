package main

import (
	"encoding/json"
	"fmt"
	"os"
	"time"

	"github.com/cloud-gov/concourse-rwlock-resource/internal/gitstore"
	"github.com/cloud-gov/concourse-rwlock-resource/internal/rwlock"
)

type Source struct {
	URI          string `json:"uri"`
	Branch       string `json:"branch"`
	PrivateKey   string `json:"private_key"`
	Username     string `json:"username"`
	Password     string `json:"password"`
	Path         string `json:"path"`
	GitUserName  string `json:"git_user_name"`
	GitUserEmail string `json:"git_user_email"`
	Depth        int    `json:"depth"`
}

type Params struct {
	Action       string `json:"action"` // acquire | release
	Mode         string `json:"mode"`   // read | write
	Lock         string `json:"lock"`
	ID           string `json:"id"`
	Timeout      string `json:"timeout"`
	PollInterval string `json:"poll_interval"`
}

type Request struct {
	Source Source `json:"source"`
	Params Params `json:"params"`
}

type Metadata struct{ Name, Value string }

type Response struct {
	Version  map[string]string `json:"version"`
	Metadata []Metadata        `json:"metadata"`
}

func parseDur(s string, def time.Duration) time.Duration {
	if s == "" {
		return def
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return def
	}
	return d
}

func main() {
	dec := json.NewDecoder(os.Stdin)
	var req Request
	if err := dec.Decode(&req); err != nil {
		fatal(err)
	}
	if req.Params.Lock == "" {
		fatal(fmt.Errorf("params.lock is required"))
	}
	mode := rwlock.Mode(req.Params.Mode)
	if mode != rwlock.Read && mode != rwlock.Write {
		fatal(fmt.Errorf("params.mode must be read or write"))
	}

	tmp, err := os.MkdirTemp("", "rw-out-*")
	if err != nil {
		fatal(err)
	}
	defer os.RemoveAll(tmp)

	s, err := gitstore.CloneOrInit(tmp, gitstore.Options{
		URI: req.Source.URI, Branch: req.Source.Branch, PathPrefix: req.Source.Path,
		GitUserName: req.Source.GitUserName, GitUserEmail: req.Source.GitUserEmail, Depth: req.Source.Depth,
	}, gitstore.Auth{SSHPrivateKey: req.Source.PrivateKey, SSHUser: "git", Username: req.Source.Username, Password: req.Source.Password})
	if err != nil {
		fatal(err)
	}

	mgr := rwlock.NewManager(s)
	timeout := parseDur(req.Params.Timeout, 10*time.Minute)
	poll := parseDur(req.Params.PollInterval, 2*time.Second)

	switch req.Params.Action + ":" + string(mode) {
	case "acquire:read":
		if err := mgr.AcquireRead(req.Params.Lock, req.Params.ID, timeout, poll); err != nil {
			fatal(err)
		}
	case "acquire:write":
		if err := mgr.AcquireWrite(req.Params.Lock, req.Params.ID, timeout, poll); err != nil {
			fatal(err)
		}
	case "release:read":
		if err := mgr.Release(req.Params.Lock, rwlock.Read, req.Params.ID); err != nil {
			fatal(err)
		}
	case "release:write":
		if err := mgr.Release(req.Params.Lock, rwlock.Write, req.Params.ID); err != nil {
			fatal(err)
		}
	default:
		fatal(fmt.Errorf("invalid action/mode: %s/%s", req.Params.Action, mode))
	}

	sha, _ := s.CurrentHEAD()
	_ = json.NewEncoder(os.Stdout).Encode(Response{
		Version:  map[string]string{"ref": sha},
		Metadata: []Metadata{{Name: "lock", Value: req.Params.Lock}, {Name: "mode", Value: string(mode)}, {Name: "id", Value: req.Params.ID}},
	})
}

func fatal(err error) { fmt.Fprintf(os.Stderr, "error: %v\n", err); os.Exit(1) }
