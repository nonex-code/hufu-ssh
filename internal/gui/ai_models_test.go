package gui

import (
	"testing"
)

// TestDetectModelsGoesThroughTheServer: the 「探测模型」 button asks the server's
// provider configuration (ai_models) — the key never reaches the window — and
// saves the merged model list with the usual ai_save edit.
func TestDetectModelsGoesThroughTheServer(t *testing.T) {
	f := startFakeSessionMux(t)
	a := readyApp()
	a.opts.Endpoint = f.ep
	attachTestServer(t, a, f.ep)

	a.detectAndSaveModels()

	if _, ok := f.callFor("ai_models"); !ok {
		t.Fatalf("ai_models was not called (calls: %+v)", f.calls)
	}
	if a.modelDetectMsg == "" || !a.modelDetectOK {
		t.Fatalf("modelDetectMsg = %q ok=%v, want the detected summary", a.modelDetectMsg, a.modelDetectOK)
	}
	// The probe is sent, and the merge is saved with a config_edit ai_save
	// carrying m1 (kept) and m2 (new) — the fake mux answers OK without
	// applying anything, so the edit is what is asserted.
	var saved map[string]any
	f.mu.Lock()
	for _, l := range f.lines {
		if op, _ := l["op"].(string); op != "config_edit" {
			continue
		}
		cfgDoc, _ := l["config"].(map[string]any)
		payload, _ := cfgDoc["data"].(map[string]any)
		if models, ok := payload["models"].([]any); ok {
			saved = map[string]any{"models": models}
		}
	}
	f.mu.Unlock()
	if saved == nil {
		t.Fatal("no ai_save edit with a model list was sent")
	}
	ids := map[string]bool{}
	for _, m := range saved["models"].([]any) {
		if doc, ok := m.(map[string]any); ok {
			if id, _ := doc["id"].(string); id != "" {
				ids[id] = true
			}
		}
	}
	if !ids["m1"] || !ids["m2"] {
		t.Fatalf("ai_save models = %v, want m1 and m2", saved["models"])
	}
}
