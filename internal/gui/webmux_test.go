package gui

import "testing"

func TestWebAccessToken(t *testing.T) {
	cases := map[string]string{
		"?access_token=abc123":         "abc123",
		"?token=t0k":                   "t0k",
		"?a=1&access_token=xyz&b=2":    "xyz",
		"?access_token=":               "",
		"?ACCESS_TOKEN=no":             "",
		"":                             "",
		"?access_token=a%2Bb":          "a+b",
		"?access_token=first&token=no": "first",
	}
	for search, want := range cases {
		if got := webAccessToken(search); got != want {
			t.Errorf("webAccessToken(%q) = %q, want %q", search, got, want)
		}
	}
}

func TestWebMuxURL(t *testing.T) {
	got, err := webMuxURL("https:", "hufu.example:7444", "?access_token=tok")
	if err != nil {
		t.Fatalf("webMuxURL: %v", err)
	}
	if got != "wss://hufu.example:7444/mux?access_token=tok" {
		t.Fatalf("https page -> %q", got)
	}
	got, err = webMuxURL("http:", "127.0.0.1:7444", "?access_token=tok")
	if err != nil {
		t.Fatalf("webMuxURL: %v", err)
	}
	if got != "ws://127.0.0.1:7444/mux?access_token=tok" {
		t.Fatalf("http page -> %q", got)
	}

	// No token: no connection is attempted, and the error is the sentence the
	// unlock screen shows.
	if _, err := webMuxURL("http:", "127.0.0.1:7444", ""); err != errWebNoToken {
		t.Fatalf("no token -> err %v, want errWebNoToken", err)
	}
	if _, err := webMuxURL("http:", "", "?access_token=tok"); err == nil {
		t.Fatal("an empty host must be refused")
	}
}
