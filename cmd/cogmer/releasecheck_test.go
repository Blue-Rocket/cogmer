package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A cloud session reads the newest release's version from its domain and says when its plugin is
// older (D-395, a cloud session says when its plugin is older than the newest release, read from a
// document its domain publishes).

func TestTheReleaseDocumentIsReadAtIdOfTheDomain(t *testing.T) {
	t.Setenv("COGMER_RELEASE_CHECK", "")
	t.Setenv("COGMER_RELEASE_DOC_URL", "")
	if got := releaseDocURL("cogmer.ai"); got != "https://id.cogmer.ai/release.json" {
		t.Errorf("the document is read at %s", got)
	}
	t.Setenv("COGMER_RELEASE_CHECK", "off")
	if got := releaseDocURL("cogmer.ai"); got != "" {
		t.Errorf("with the check off the document is read at %s", got)
	}
}

func TestTheReleaseDocumentNamesAVersionOfDottedNumbers(t *testing.T) {
	for body, want := range map[string]string{
		`{"version":"0.11.2"}`:                       "0.11.2",
		`{"version":"1.0","published":"2026-12-02"}`: "1.0",
	} {
		if got, err := parseReleaseDoc([]byte(body)); err != nil || got != want {
			t.Errorf("%s read as %q, %v", body, got, err)
		}
	}
	for _, body := range []string{`{"version":"v0.11.2"}`, `{"version":""}`, `{}`, `0.11.2`, `{"version":"0.11.2-rc1"}`} {
		if got, err := parseReleaseDoc([]byte(body)); err == nil {
			t.Errorf("%s was read as %q", body, got)
		}
	}
}

func TestACloudSessionSaysWhenItsPluginIsOlderThanTheNewestRelease(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"version":"0.11.4"}`))
	}))
	t.Cleanup(srv.Close)
	real := version
	version = "0.11.2"
	t.Cleanup(func() { version = real })
	d := &Daemon{}
	if st := d.releaseState(); st.Outdated || st.Newest != "" {
		t.Errorf("before any read the state is %+v", st)
	}
	if err := d.fetchNewestRelease(context.Background(), srv.Client(), srv.URL); err != nil {
		t.Fatal(err)
	}
	if st := d.releaseState(); !st.Outdated || st.Newest != "0.11.4" || st.Version != "0.11.2" {
		t.Errorf("the state is %+v", st)
	}
	text := strings.Join(strings.Fields(outdatedPluginText("0.11.2", "0.11.4")), " ")
	for _, want := range []string{"plugin is 0.11.2", "newest release is 0.11.4", "Settings, Customize, Plugins", "Check for updates"} {
		if !strings.Contains(text, want) {
			t.Errorf("the status lacks %q: %q", want, text)
		}
	}
	for _, plugin := range []string{"0.11.4", "0.12.0", "dev"} {
		if got := outdatedPluginText(plugin, "0.11.4"); got != "" {
			t.Errorf("a plugin of %s is called out of date: %q", plugin, got)
		}
	}
}

func TestAReleaseDocumentThatDoesNotReadChangesNothing(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/long" {
			_, _ = w.Write([]byte(`{"version":"0.11.4","pad":"` + strings.Repeat("x", maxReleaseDoc) + `"}`))
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)
	d := &Daemon{}
	d.newest.set("0.11.3")
	for _, path := range []string{"/missing", "/long"} {
		if err := d.fetchNewestRelease(context.Background(), srv.Client(), srv.URL+path); err == nil {
			t.Errorf("%s was taken", path)
		}
	}
	if got := d.newest.get(); got != "0.11.3" {
		t.Errorf("a document that did not read left %q", got)
	}
}
