package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net"
	"os"
	"os/signal"
	"syscall"
	"time"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func run() error {
	addr := flag.String("addr", ":8080", "listen address")
	workers := flag.Int("workers", 3, "number of workers (at least 2)")
	queueSize := flag.Int("queue", 10, "task queue capacity")
	taskTimeout := flag.Duration("task-timeout", 30*time.Second, "time limit for processing one task")
	shutdownTimeout := flag.Duration("shutdown-timeout", 10*time.Second, "time limit for graceful shutdown")
	delay := flag.Duration("delay", 0, "simulated extra processing time per task")
	flag.Parse()

	m, err := NewManager(URLAnalyzer{Delay: *delay}, *workers, *queueSize, WithTaskTimeout(*taskTimeout))
	if err != nil {
		return err
	}

	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		m.Stop()
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	log.Printf("listening on %s (workers=%d, queue=%d)", ln.Addr(), *workers, *queueSize)
	if err := serve(ctx, ln, m, *shutdownTimeout); err != nil {
		return err
	}
	log.Println("stopped")
	return nil
}
