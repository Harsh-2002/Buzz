package api_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"sync"
	"testing"

	"github.com/Harsh-2002/Buzz/backend/internal/store"
)

func TestQuickConnectFlowAndConcurrentCompletion(t *testing.T) {
	h := newHarness(t)
	resp, data := h.do(http.MethodPost, "/api/v1/auth/quick-connect/start", "", map[string]string{"deviceId": "device-qc-1"})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("QC start = %d: %s", resp.StatusCode, string(data))
	}
	var start struct {
		FlowID    string `json:"flowId"`
		Code      string `json:"code"`
		ExpiresAt string `json:"expiresAt"`
	}
	if err := json.Unmarshal(data, &start); err != nil {
		t.Fatal(err)
	}
	if start.FlowID == "" || len(start.Code) != 6 {
		t.Fatalf("QC start = %+v", start)
	}
	cookies := h.client.Jar.Cookies(mustURL(t, h.server.URL))
	qcValue := ""
	for _, cookie := range cookies {
		if cookie.Name == "__Host-music_qc" {
			qcValue = cookie.Value
		}
	}
	if qcValue == "" {
		t.Fatal("QC cookie missing")
	}

	resp, data = h.do(http.MethodGet, "/api/v1/auth/quick-connect/"+start.FlowID, "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("QC status = %d", resp.StatusCode)
	}
	var status struct {
		State string `json:"state"`
	}
	if err := json.Unmarshal(data, &status); err != nil {
		t.Fatal(err)
	}
	if status.State != "pending" {
		t.Fatalf("QC pending state = %q", status.State)
	}

	token, userID := h.loginFake("Demo A", "fixture-usr-a", "device-qc-authorizer")
	req, _ := http.NewRequest(http.MethodPost, h.app.FixtureURL+"/QuickConnect/Authorize?code="+start.Code+"&userId="+userID, nil)
	req.Header.Set("Authorization", mediaHeader(token, "device-qc-authorizer"))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("upstream authorize = %d", resp.StatusCode)
	}

	resp, data = h.do(http.MethodGet, "/api/v1/auth/quick-connect/"+start.FlowID, "", nil)
	if resp.StatusCode != http.StatusOK || decodeState(t, data) != "authorized" {
		t.Fatalf("QC authorized poll = %d %s", resp.StatusCode, string(data))
	}

	// Two concurrent completions with the same qc cookie both succeed, but
	// only one app session and one upstream token are created.
	beforeTokens := h.app.FixtureHandler.ActiveTokens()
	var wg sync.WaitGroup
	statuses := make([]int, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			client := &http.Client{Transport: h.client.Transport}
			req, err := http.NewRequest(http.MethodPost, h.server.URL+"/api/v1/auth/quick-connect/"+start.FlowID+"/complete", nil)
			if err != nil {
				statuses[index] = -1
				return
			}
			req.Header.Set("Origin", h.origin)
			req.Header.Set("Cookie", "__Host-music_qc="+qcValue)
			resp, err := client.Do(req)
			if err != nil {
				statuses[index] = -1
				return
			}
			io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			statuses[index] = resp.StatusCode
		}(i)
	}
	wg.Wait()
	if statuses[0] != http.StatusOK || statuses[1] != http.StatusOK {
		t.Fatalf("concurrent completion statuses = %v, want [200 200]", statuses)
	}
	if after := h.app.FixtureHandler.ActiveTokens(); after != beforeTokens+1 {
		t.Fatalf("upstream tokens = %d, want %d", after, beforeTokens+1)
	}
}

func decodeState(t *testing.T, data []byte) string {
	t.Helper()
	var value struct {
		State string `json:"state"`
	}
	if err := json.Unmarshal(data, &value); err != nil {
		t.Fatal(err)
	}
	return value.State
}

func mustURL(t *testing.T, raw string) *url.URL {
	t.Helper()
	parsed, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return parsed
}

func TestQuickConnectSwitchesAccountAndDeletesPreviousSession(t *testing.T) {
	h := newHarness(t)
	h.login("Demo A", "fixture-usr-a", "qc-switch-old")
	old := h.currentSession(t)

	resp, data := h.do(http.MethodPost, "/api/v1/auth/quick-connect/start", "", map[string]string{"deviceId": "device-qc-switch"})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("QC start = %d: %s", resp.StatusCode, data)
	}
	var start struct {
		FlowID string `json:"flowId"`
		Code   string `json:"code"`
	}
	if err := json.Unmarshal(data, &start); err != nil {
		t.Fatal(err)
	}
	token, userID := h.loginFake("Demo B", "fixture-usr-b", "device-qc-switch-authorizer")
	req, _ := http.NewRequest(http.MethodPost, h.app.FixtureURL+"/QuickConnect/Authorize?code="+start.Code+"&userId="+userID, nil)
	req.Header.Set("Authorization", mediaHeader(token, "device-qc-switch-authorizer"))
	authorized, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, authorized.Body)
	authorized.Body.Close()
	if authorized.StatusCode != http.StatusNoContent {
		t.Fatalf("upstream authorize = %d", authorized.StatusCode)
	}

	resp, data = h.do(http.MethodPost, "/api/v1/auth/quick-connect/"+start.FlowID+"/complete", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("QC complete = %d: %s", resp.StatusCode, data)
	}
	if _, err := h.app.Store.GetSessionByID(context.Background(), old.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("previous account session survived: %v", err)
	}
	state := h.authState()
	if !state.Authenticated || state.User == nil || state.User.Name != "Demo B" {
		t.Fatalf("state after account switch = %+v", state)
	}
}
