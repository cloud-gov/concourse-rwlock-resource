package main

import (
	"encoding/json"
	"os"
)

type Request struct {
	Version map[string]string `json:"version"`
}

type Metadata struct{ Name, Value string }

type Response struct {
	Version  map[string]string `json:"version"`
	Metadata []Metadata        `json:"metadata"`
}

func main() {
	dec := json.NewDecoder(os.Stdin)
	var req Request
	_ = dec.Decode(&req)
	resp := Response{Version: req.Version, Metadata: []Metadata{{Name: "ref", Value: req.Version["ref"]}}}
	_ = json.NewEncoder(os.Stdout).Encode(resp)
}
