package shell

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestRunDetachesOnForegroundTimeout(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "finished.txt")
	start := time.Now()
	res, err := Run(context.Background(), Request{
		Command:             "sleep 1 && touch finished.txt",
		Dir:                 dir,
		Timeout:             100 * time.Millisecond,
		BackgroundOnTimeout: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(start); elapsed > 900*time.Millisecond {
		t.Fatalf("Run blocked for %s; detach should return at the timeout", elapsed)
	}
	if !res.Background || res.BackgroundPID <= 0 || res.OutputPath == "" {
		t.Fatalf("expected background detach result, got %+v", res)
	}
	// The detached process must keep running and complete its work.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(marker); err == nil {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("detached process did not finish its work")
	_ = marker
}

func TestRunWithoutDetachStillTimesOut(t *testing.T) {
	dir := t.TempDir()
	res, err := Run(context.Background(), Request{
		Command: "sleep 2",
		Dir:     dir,
		Timeout: 100 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Background || !res.TimedOut {
		t.Fatalf("expected classic timeout result, got %+v", res)
	}
}
