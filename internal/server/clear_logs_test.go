package server_test

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestClearLogsAPI(t *testing.T) {
	ts, path := newTestServer(t)
	client := ts.Client()
	login := request(t, client, http.MethodPost, ts.URL+"/api/login", map[string]string{"password": "secret"}, nil)
	cookie := login.Cookies()[0]

	add := request(t, client, http.MethodPost, ts.URL+"/api/apps", map[string]any{
		"name":     "demo",
		"repo":     "r",
		"services": []string{"scheduler"},
	}, cookie)
	if add.StatusCode != http.StatusCreated {
		t.Fatalf("add status = %d", add.StatusCode)
	}
	logPath := filepath.Join(filepath.Dir(path), "schedule.log")
	if err := os.WriteFile(logPath, []byte("[demo] one\n[other] keep\n[demo] two\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest(http.MethodDelete, ts.URL+"/api/apps/demo/logs?role=scheduler", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.AddCookie(cookie)
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("clear status = %d", resp.StatusCode)
	}
	data, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(data)) != "[other] keep" {
		t.Fatalf("schedule.log = %q", data)
	}

	req, _ = http.NewRequest(http.MethodDelete, ts.URL+"/api/apps/demo/logs?role=bogus", nil)
	req.AddCookie(cookie)
	resp, err = client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("unknown role status = %d", resp.StatusCode)
	}

	if resp := request(t, client, http.MethodDelete, ts.URL+"/api/apps/demo/logs", nil, nil); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated clear status = %d", resp.StatusCode)
	}
}
