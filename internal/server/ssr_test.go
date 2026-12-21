package server_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/RohitLad/goku/internal/config"
)

func TestAPICreatesSSRAppAndRejectsSSRWithoutWeb(t *testing.T) {
	ts, path := newTestServer(t)
	client := ts.Client()
	login := request(t, client, http.MethodPost, ts.URL+"/api/login", map[string]string{"password": "secret"}, nil)
	cookie := login.Cookies()[0]

	resp := request(t, client, http.MethodPost, ts.URL+"/api/apps", map[string]any{
		"name":     "demo",
		"repo":     "git@github.com:me/demo.git",
		"domain":   "demo.example.com",
		"services": []string{"web", "ssr"},
	}, cookie)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("add status = %d", resp.StatusCode)
	}
	var view map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&view); err != nil {
		t.Fatal(err)
	}
	if view["ssr_port"].(float64) != float64(config.FirstSSRPort) {
		t.Fatalf("ssr_port = %v", view["ssr_port"])
	}
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Apps["demo"].SSRPort != config.FirstSSRPort {
		t.Fatalf("stored ssr port = %d", cfg.Apps["demo"].SSRPort)
	}

	bad := request(t, client, http.MethodPost, ts.URL+"/api/apps", map[string]any{
		"name":     "bad",
		"repo":     "git@github.com:me/bad.git",
		"domain":   "bad.example.com",
		"services": []string{"ssr"},
	}, cookie)
	if bad.StatusCode != http.StatusBadRequest {
		t.Fatalf("ssr without web status = %d", bad.StatusCode)
	}
}
