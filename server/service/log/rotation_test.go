package log

import (
	"os"
	"path/filepath"
	"sort"
	"testing"
	"time"

	configModel "oneclickvirt/model/config"
)

func TestRotatingFileWriterSplitsAtMaxSize(t *testing.T) {
	baseDir := t.TempDir()
	writer := NewRotatingFileWriter("info", &configModel.DailyLogConfig{
		BaseDir:    baseDir,
		MaxSize:    5,
		MaxBackups: 10,
		MaxAge:     30,
		LocalTime:  true,
	})
	t.Cleanup(func() { _ = writer.Close() })

	if n, err := writer.Write([]byte("1234\n")); err != nil || n != 5 {
		t.Fatalf("first log write = (%d, %v), want (5, nil)", n, err)
	}
	if n, err := writer.Write([]byte("5678\n")); err != nil || n != 5 {
		t.Fatalf("second log write = (%d, %v), want (5, nil)", n, err)
	}

	dateDir := filepath.Join(baseDir, time.Now().Format("2006-01-02"))
	entries, err := os.ReadDir(dateDir)
	if err != nil {
		t.Fatalf("read date log directory: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("log files = %d, want 2 after exceeding MaxSize", len(entries))
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	contents := make([]string, 0, len(entries))
	for _, entry := range entries {
		data, readErr := os.ReadFile(filepath.Join(dateDir, entry.Name()))
		if readErr != nil {
			t.Fatalf("read %s: %v", entry.Name(), readErr)
		}
		contents = append(contents, string(data))
	}
	sort.Strings(contents)
	if contents[0] != "1234\n" || contents[1] != "5678\n" {
		t.Fatalf("rotated log contents = %#v, want separate records", contents)
	}
}

func TestRotatingFileWriterReloadsExistingSizeAfterRestart(t *testing.T) {
	baseDir := t.TempDir()
	config := &configModel.DailyLogConfig{
		BaseDir:    baseDir,
		MaxSize:    5,
		MaxBackups: 10,
		MaxAge:     30,
		LocalTime:  true,
	}

	first := NewRotatingFileWriter("info", config)
	if n, err := first.Write([]byte("1234\n")); err != nil || n != 5 {
		t.Fatalf("first log write = (%d, %v), want (5, nil)", n, err)
	}
	if err := first.Close(); err != nil {
		t.Fatalf("close first writer: %v", err)
	}

	second := NewRotatingFileWriter("info", config)
	t.Cleanup(func() { _ = second.Close() })
	if n, err := second.Write([]byte("5678\n")); err != nil || n != 5 {
		t.Fatalf("post-restart log write = (%d, %v), want (5, nil)", n, err)
	}

	dateDir := filepath.Join(baseDir, time.Now().Format("2006-01-02"))
	entries, err := os.ReadDir(dateDir)
	if err != nil {
		t.Fatalf("read date log directory: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("log files after restart = %d, want 2", len(entries))
	}
}
