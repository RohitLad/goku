package server

import (
	"path/filepath"
	"testing"

	"github.com/RohitLad/goku/internal/config"
)

func TestAppViewHidesDeployLogLines(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "goku.toml")
	cfg, err := config.Create(path, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := cfg.Add(path, &config.App{Name: "demo", Repo: "r", Domain: "demo.example.com", Services: []string{"web"}}); err != nil {
		t.Fatal(err)
	}
	job := &Job{ID: "job-1", App: "demo", Status: "done", Lines: []string{"deploying", "done"}}
	s := &Server{ConfigPath: path, jobs: map[string]*Job{"demo": job}, logins: map[string]*loginBucket{}}

	view := s.appView(cfg, cfg.Apps["demo"])
	if view.Deploy == nil {
		t.Fatal("expected deploy status in app view")
	}
	if view.Deploy.Status != "done" || view.Deploy.ID != "job-1" {
		t.Fatalf("deploy view = %+v", view.Deploy)
	}
	if len(view.Deploy.Lines) != 0 {
		t.Fatalf("app list should not include deploy log lines, got %v", view.Deploy.Lines)
	}
	if snap := job.snapshot(); len(snap.Lines) != 2 {
		t.Fatalf("deploy status endpoint lost lines: %v", snap.Lines)
	}
}
