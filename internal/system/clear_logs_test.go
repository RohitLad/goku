package system

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/RohitLad/goku/internal/config"
)

func TestClearAppLogsSetsSinceMarkerForServiceLogs(t *testing.T) {
	cfg := config.Default()
	cfg.Root = t.TempDir()
	before := time.Now().UTC().Add(-time.Second)
	if err := ClearAppLogs(cfg, "demo", config.ServiceWeb); err != nil {
		t.Fatal(err)
	}
	marker := logClearSince(cfg, "demo", config.ServiceWeb)
	if marker == "" {
		t.Fatal("missing clear marker")
	}
	parsed, err := time.Parse(time.RFC3339Nano, marker)
	if err != nil {
		t.Fatalf("marker timestamp %q: %v", marker, err)
	}
	if parsed.Before(before) {
		t.Fatalf("marker %v is too old", parsed)
	}
	info, err := os.Stat(logClearMarkerPath(cfg, "demo", config.ServiceWeb))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("marker mode = %o", info.Mode().Perm())
	}
	if got := logClearSince(cfg, "other", config.ServiceWeb); got != "" {
		t.Fatalf("unexpected marker for other app: %q", got)
	}
}

func TestClearAppLogsFiltersScheduleLogByApp(t *testing.T) {
	cfg := config.Default()
	cfg.Root = t.TempDir()
	path := filepath.Join(cfg.Root, "schedule.log")
	original := "[demo] one\n[other] keep\n[demo] two\n"
	if err := os.WriteFile(path, []byte(original), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := ClearAppLogs(cfg, "demo", config.ServiceScheduler); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := string(data); got != "[other] keep\n" {
		t.Fatalf("schedule.log = %q", got)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := ClearAppLogs(cfg, "demo", config.ServiceScheduler); err != nil {
		t.Fatalf("missing schedule.log should be ignored: %v", err)
	}
	if err := ClearAppLogs(cfg, "demo", "bogus"); err == nil {
		t.Fatal("expected unknown role error")
	}
	if marker := logClearSince(cfg, "demo", config.ServiceQueue); marker != "" {
		t.Fatalf("queue marker = %q", marker)
	}
	if !strings.Contains(original, "[other]") {
		t.Fatal("test setup error")
	}
}
