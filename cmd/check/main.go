package main

import (
	"encoding/json"
	"fmt"
	"os"
	"time"

	"github.com/cloud-gov/concourse-rwlock-resource/internal/gitstore"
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

type Request struct {
	Source  Source            `json:"source"`
	Version map[string]string `json:"version"`
}

type Version struct {
	Ref string `json:"ref"`
}

func main() {
	dec := json.NewDecoder(os.Stdin)
	var req Request
	if err := dec.Decode(&req); err != nil {
		fatal(err)
	}

	tmp, err := os.MkdirTemp("", "rw-check-*")
	if err != nil {
		fatal(err)
	}
	defer os.RemoveAll(tmp)

	s, err := gitstore.CloneOrInit(tmp, gitstore.Options{
		URI: req.Source.URI, Branch: req.Source.Branch, PathPrefix: req.Source.Path,
		GitUserName: req.Source.GitUserName, GitUserEmail: req.Source.GitUserEmail, Depth: req.Source.Depth,
	}, gitstore.Auth{SSHPrivateKey: req.Source.PrivateKey, SSHUser: "git", Username: req.Source.Username, Password: req.Source.Password})
	if err != nil { // empty repo or missing branch -> return empty
		json.NewEncoder(os.Stdout).Encode([]Version{})
		return
	}
	_ = s.PullRebase()
	sha, err := s.CurrentHEAD()
	if err != nil {
		json.NewEncoder(os.Stdout).Encode([]Version{})
		return
	}
	_ = json.NewEncoder(os.Stdout).Encode([]Version{{Ref: sha}})
	_ = os.Chtimes(tmp, time.Now(), time.Now())
}

func fatal(err error) { fmt.Fprintf(os.Stderr, "error: %v\n", err); os.Exit(1) }
