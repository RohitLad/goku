package server_test

import (
	"net/http"
	"testing"
)

func TestLoginRateLimitAndSessionTTL(t *testing.T) {
	ts, _ := newTestServer(t)
	client := ts.Client()

	for i := 0; i < maxLoginFailuresForTest; i++ {
		resp := request(t, client, http.MethodPost, ts.URL+"/api/login", map[string]string{"password": "wrong"}, nil)
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("attempt %d status = %d", i+1, resp.StatusCode)
		}
	}
	blocked := request(t, client, http.MethodPost, ts.URL+"/api/login", map[string]string{"password": "secret"}, nil)
	if blocked.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("blocked status = %d", blocked.StatusCode)
	}
	if blocked.Header.Get("Retry-After") == "" {
		t.Fatal("missing Retry-After header")
	}
}

func TestSuccessfulLoginSessionTTL(t *testing.T) {
	ts, _ := newTestServer(t)
	login := request(t, ts.Client(), http.MethodPost, ts.URL+"/api/login", map[string]string{"password": "secret"}, nil)
	if login.StatusCode != http.StatusOK {
		t.Fatalf("login status = %d", login.StatusCode)
	}
	cookies := login.Cookies()
	if len(cookies) == 0 {
		t.Fatal("missing session cookie")
	}
	wantTTL := 7 * 24 * 60 * 60
	if cookies[0].MaxAge != wantTTL {
		t.Fatalf("cookie MaxAge = %d, want %d", cookies[0].MaxAge, wantTTL)
	}
	if !cookies[0].HttpOnly || cookies[0].SameSite != http.SameSiteLaxMode {
		t.Fatalf("cookie flags = %+v", cookies[0])
	}
}

const maxLoginFailuresForTest = 5
