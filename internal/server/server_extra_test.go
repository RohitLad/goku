package server_test

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/RohitLad/goku/internal/config"
)

func TestLoginFailuresTamperedCookieAndLogout(t *testing.T) {
	ts, _ := newTestServer(t)
	client := ts.Client()

	if resp := request(t, client, http.MethodPost, ts.URL+"/api/login", map[string]string{"password": "wrong"}, nil); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("wrong password status = %d", resp.StatusCode)
	}

	login := request(t, client, http.MethodPost, ts.URL+"/api/login", map[string]string{"password": "secret"}, nil)
	if login.StatusCode != http.StatusOK {
		t.Fatalf("login status = %d", login.StatusCode)
	}
	cookie := login.Cookies()[0]
	if resp := request(t, client, http.MethodGet, ts.URL+"/api/apps", nil, cookie); resp.StatusCode != http.StatusOK {
		t.Fatalf("authenticated status = %d", resp.StatusCode)
	}

	tampered := &http.Cookie{Name: cookie.Name, Value: cookie.Value[:len(cookie.Value)-1] + "0"}
	if tampered.Value == cookie.Value {
		tampered.Value = cookie.Value[:len(cookie.Value)-1] + "1"
	}
	if resp := request(t, client, http.MethodGet, ts.URL+"/api/apps", nil, tampered); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("tampered cookie status = %d", resp.StatusCode)
	}

	logout := request(t, client, http.MethodPost, ts.URL+"/api/logout", nil, cookie)
	if logout.StatusCode != http.StatusOK {
		t.Fatalf("logout status = %d", logout.StatusCode)
	}
	cleared := false
	for _, c := range logout.Cookies() {
		if c.Name == cookie.Name && (c.MaxAge < 0 || c.Value == "") {
			cleared = true
		}
	}
	if !cleared {
		t.Fatalf("logout did not clear cookie: %+v", logout.Cookies())
	}
}

func TestDuplicateAppAndValidationErrors(t *testing.T) {
	ts, _ := newTestServer(t)
	client := ts.Client()
	login := request(t, client, http.MethodPost, ts.URL+"/api/login", map[string]string{"password": "secret"}, nil)
	cookie := login.Cookies()[0]

	bad := request(t, client, http.MethodPost, ts.URL+"/api/apps", map[string]any{
		"name": "Bad Name", "repo": "r", "domain": "bad.example.com",
	}, cookie)
	if bad.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid name status = %d", bad.StatusCode)
	}

	for i := 0; i < 2; i++ {
		resp := request(t, client, http.MethodPost, ts.URL+"/api/apps", map[string]any{
			"name": "demo", "repo": "r", "domain": "demo.example.com", "services": []string{"web"},
		}, cookie)
		if i == 0 && resp.StatusCode != http.StatusCreated {
			t.Fatalf("first add status = %d", resp.StatusCode)
		}
		if i == 1 && resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("duplicate add status = %d", resp.StatusCode)
		}
	}
}

func TestWebhookIgnoresOtherBranchesAndUnconfiguredApps(t *testing.T) {
	ts, path := newTestServer(t)
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	app := &config.App{Name: "demo", Repo: "r", Domain: "demo.example.com", WebhookSecret: "hook-secret"}
	if err := cfg.Add(path, app); err != nil {
		t.Fatal(err)
	}

	body := []byte(`{"ref":"refs/heads/other"}`)
	mac := hmac.New(sha256.New, []byte("hook-secret"))
	mac.Write(body)
	req, err := http.NewRequest(http.MethodPost, ts.URL+"/hooks/github/demo", strings.NewReader(string(body)))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-GitHub-Event", "push")
	req.Header.Set("X-Hub-Signature-256", "sha256="+hex.EncodeToString(mac.Sum(nil)))
	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var payload map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK || payload["ignored"] != true {
		t.Fatalf("wrong-branch webhook = %d %+v", resp.StatusCode, payload)
	}

	req, _ = http.NewRequest(http.MethodPost, ts.URL+"/hooks/github/missing", strings.NewReader(string(body)))
	resp, err = ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("missing app webhook status = %d", resp.StatusCode)
	}
}
