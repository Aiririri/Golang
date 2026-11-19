package main

import (
	"errors"
	"fmt"
	"os"
)

const (
	workers   = 3
	queueSize = 10
)

func main() {
	urls := os.Args[1:]
	if len(urls) == 0 {
		urls = []string{
			"https://Example.com:8443/docs/go/intro?lang=en&v=1#top",
			"http://example.com",
			"https://go.dev/doc/install",
			"ftp://example.com",
			"",
		}
	}

	m, err := NewManager(URLAnalyzer{}, workers, queueSize)
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}

	var ids []string
	for _, u := range urls {
		t, err := m.Create(u)
		if errors.Is(err, ErrInvalidInput) {
			fmt.Printf("rejected %q: %v\n", u, err)
			continue
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			os.Exit(1)
		}
		if err := m.Submit(t.ID); err != nil {
			fmt.Printf("not submitted %s: %v\n", t.ID, err)
			continue
		}
		ids = append(ids, t.ID)
	}

	m.Stop()

	for _, id := range ids {
		t, err := m.Get(id)
		if err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			os.Exit(1)
		}
		fmt.Printf("%s [%s] %s\n  %+v\n", t.ID, t.Status, t.Input, t.Result)
	}
}
