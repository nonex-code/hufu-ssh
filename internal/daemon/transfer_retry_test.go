package daemon

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestFileFilter(t *testing.T) {
	cases := []struct {
		name   string
		filter FileFilter
		file   string
		want   bool
	}{
		{"empty allows everything", FileFilter{}, "app.log", true},
		{"include matches dot form", FileFilter{Include: []string{".txt"}}, "notes.txt", true},
		{"include matches bare form", FileFilter{Include: []string{"txt"}}, "notes.txt", true},
		{"include matches star form", FileFilter{Include: []string{"*.txt"}}, "notes.txt", true},
		{"include rejects other suffix", FileFilter{Include: []string{"txt"}}, "app.log", false},
		{"include is case insensitive", FileFilter{Include: []string{"TXT"}}, "Notes.TXT", true},
		{"include multi-part suffix", FileFilter{Include: []string{"tar.gz"}}, "build.tar.gz", true},
		{"exclude wins", FileFilter{Include: []string{"txt"}, Exclude: []string{"secret.txt"}}, "secret.txt", false},
		{"exclude alone", FileFilter{Exclude: []string{".log"}}, "app.log", false},
		{"exclude leaves others", FileFilter{Exclude: []string{".log"}}, "app.txt", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := c.filter.Allow(c.file); got != c.want {
				t.Fatalf("Allow(%q) = %v, want %v", c.file, got, c.want)
			}
		})
	}
}

func TestTransferWithRetryResumesAfterFailure(t *testing.T) {
	attempts := 0
	resumes := []bool{}
	n, err := (&Files{}).transferWithRetry(context.Background(),
		Transfer{Retries: 2, RetryDelay: time.Millisecond},
		func(resume bool) (int64, error) {
			attempts++
			resumes = append(resumes, resume)
			if attempts < 3 {
				return 10 * int64(attempts), errors.New("connection reset")
			}
			return 100, nil
		})
	if err != nil {
		t.Fatal(err)
	}
	if attempts != 3 || n != 100 {
		t.Fatalf("attempts = %d, size = %d", attempts, n)
	}
	if resumes[0] || !resumes[1] || !resumes[2] {
		t.Fatalf("resume flags = %v", resumes)
	}
}

func TestTransferWithRetrySurfacesTheLastError(t *testing.T) {
	boom := errors.New("still broken")
	attempts := 0
	_, err := (&Files{}).transferWithRetry(context.Background(),
		Transfer{Retries: 1, RetryDelay: time.Millisecond},
		func(bool) (int64, error) {
			attempts++
			return 0, boom
		})
	if !errors.Is(err, boom) || attempts != 2 {
		t.Fatalf("err = %v, attempts = %d", err, attempts)
	}
}

func TestTransferWithRetryStopsOnCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	attempts := 0
	_, err := (&Files{}).transferWithRetry(ctx,
		Transfer{Retries: 5, RetryDelay: time.Hour},
		func(bool) (int64, error) {
			attempts++
			cancel()
			return 0, errors.New("reset")
		})
	if !errors.Is(err, context.Canceled) || attempts != 1 {
		t.Fatalf("err = %v, attempts = %d", err, attempts)
	}
}
