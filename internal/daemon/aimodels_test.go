package daemon

// Tests for ai_models: the server asks the configured provider for its model
// list with the vault's key, answers the ids, and never lets the key out — not
// in the reply, not in an error text (even when the provider echoes it).

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/nonex-code/hufu-ssh/internal/proto"
	"github.com/nonex-code/hufu-ssh/internal/wire"
)

func aiConfigServer(t *testing.T, endpoint, key string) *Server {
	t.Helper()
	doc := `{"hosts": {}, "ai": {"enabled": true, "endpoint": ` + quoteJSON(endpoint) + `, "api_key": ` + quoteJSON(key) + `}}`
	s, _ := configEditServer(t, doc)
	return s
}

func TestAIModelsListsProviderModels(t *testing.T) {
	const key = "sk-test-key-0042"
	var seenAuth, seenPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenAuth, seenPath = r.Header.Get("Authorization"), r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"object":"list","data":[{"id":"gpt-4o"},{"id":"gpt-4o-mini"},{"id":""},{"id":"gpt-4o"}]}`))
	}))
	defer srv.Close()

	// A trailing slash on the endpoint must not double the slash.
	s := aiConfigServer(t, srv.URL+"/", key)
	ctx := withRequestSource(context.Background(), proto.SourceCLI)
	r := s.dispatch(ctx, proto.Request{Op: proto.OpAIModels})
	if !r.OK {
		t.Fatalf("ai_models = %+v", r.Error)
	}
	if seenAuth != "Bearer "+key {
		t.Fatalf("Authorization header = %q, want the vault key as a bearer", seenAuth)
	}
	if seenPath != "/models" {
		t.Fatalf("requested path = %q, want /models", seenPath)
	}
	var view struct {
		Models []string `json:"models"`
		Count  int      `json:"count"`
	}
	if err := json.Unmarshal(r.Data, &view); err != nil {
		t.Fatalf("data %s: %v", r.Data, err)
	}
	if len(view.Models) != 2 || view.Models[0] != "gpt-4o" || view.Models[1] != "gpt-4o-mini" || view.Count != 2 {
		t.Fatalf("models = %+v, want gpt-4o + gpt-4o-mini (blanks dropped, duplicates merged)", view)
	}
	if strings.Contains(string(r.Data), key) {
		t.Fatalf("the reply carries the API key: %s", r.Data)
	}
}

func TestAIModelsErrorsNeverCarryTheKey(t *testing.T) {
	const key = "sk-test-key-0042"
	ctx := withRequestSource(context.Background(), proto.SourceCLI)

	// A provider that refuses the key and echoes it in the body.
	refuse := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"invalid api key ` + key + ` (sent as Bearer ` + key + `)"}`))
	}))
	defer refuse.Close()
	r := aiConfigServer(t, refuse.URL, key).dispatch(ctx, proto.Request{Op: proto.OpAIModels})
	if r.Error == nil || r.Error.Code != proto.ErrRemote {
		t.Fatalf("401 from the provider = %+v, want remote_failed", r.Error)
	}
	if !strings.Contains(r.Error.Message, "401") {
		t.Fatalf("the error should name the status: %q", r.Error.Message)
	}
	if strings.Contains(r.Error.Message, key) || strings.Contains(r.Error.Message, "sk-test") {
		t.Fatalf("the error message leaked the key: %q", r.Error.Message)
	}

	// A 200 whose body is not a model list.
	html := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`<html>login page</html>`))
	}))
	defer html.Close()
	r = aiConfigServer(t, html.URL, key).dispatch(ctx, proto.Request{Op: proto.OpAIModels})
	if r.Error == nil || r.Error.Code != proto.ErrRemote {
		t.Fatalf("a non-JSON answer = %+v, want remote_failed", r.Error)
	}
	if strings.Contains(r.Error.Message, key) {
		t.Fatalf("the error message leaked the key: %q", r.Error.Message)
	}

	// Nothing reachable (a closed port): a transport error, still no key.
	r = aiConfigServer(t, "http://127.0.0.1:1", key).dispatch(ctx, proto.Request{Op: proto.OpAIModels})
	if r.Error == nil || r.Error.Code != proto.ErrRemote {
		t.Fatalf("an unreachable provider = %+v, want remote_failed", r.Error)
	}
	if strings.Contains(r.Error.Message, key) {
		t.Fatalf("the transport error leaked the key: %q", r.Error.Message)
	}

	// No endpoint / key configured: a clear config error, no request made.
	empty, _ := configEditServer(t, `{"hosts": {}}`)
	if r := empty.dispatch(ctx, proto.Request{Op: proto.OpAIModels}); r.Error == nil || r.Error.Code != proto.ErrConfig {
		t.Fatalf("ai_models without a provider = %+v, want config", r.Error)
	}
}

func TestAIModelsCapability(t *testing.T) {
	s := newTestServer(t, nil, "correct-horse")
	machine := wire.DeviceIdentity{ID: "m1", Kind: wire.DeviceMCP, Caps: allCapsForTest()}
	if perr := s.muxGate(machine, proto.OpAIModels); perr == nil || perr.Code != proto.ErrBlocked {
		t.Fatalf("ai_models for a machine device = %+v, want blocked (human-only)", perr)
	}
	reader := wire.DeviceIdentity{ID: "d1", Kind: wire.DeviceCLI, Caps: []string{"read"}}
	if perr := s.muxGate(reader, proto.OpAIModels); perr != nil {
		t.Fatalf("ai_models with read = %+v, want allowed", perr)
	}
}
