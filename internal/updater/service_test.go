package updater

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSemverAndChecksumParsing(t *testing.T) {
	if compareSemver("v8.1.0", "v8.0.0") <= 0 {
		t.Fatal("expected v8.1.0 > v8.0.0")
	}
	if compareSemver("8.0.1", "v8.0.0") <= 0 {
		t.Fatal("expected 8.0.1 > v8.0.0")
	}
	if compareSemver("v8.0.0", "v8.0.0") != 0 {
		t.Fatal("expected equal versions")
	}
	if compareSemver("v8.0.0-beta.1", "v8.0.0") >= 0 {
		t.Fatal("expected prerelease < release")
	}

	fakeHash := strings.Repeat("a", 64)
	sums := fakeHash + "  BioPlayout-windows-amd64.exe\n"
	got, ok := parseSHA256Sums(sums, "BioPlayout-windows-amd64.exe")
	if !ok || got != fakeHash {
		t.Fatalf("unexpected checksum parse result: %q ok=%v", got, ok)
	}
}

func TestDownloadHostAllowlist(t *testing.T) {
	for _, good := range []string{
		"https://github.com/user/repo/releases/download/v8.1.0/BioPlayout-windows-amd64.exe",
		"https://objects.githubusercontent.com/github-production-release-asset/123",
	} {
		if err := validateDownloadURL(good); err != nil {
			t.Fatalf("expected %q allowed, got %v", good, err)
		}
	}
	for _, bad := range []string{
		"http://github.com/user/repo/releases/download/v8.1.0/a.exe",
		"https://evil.example.com/BioPlayout-windows-amd64.exe",
	} {
		if err := validateDownloadURL(bad); err == nil {
			t.Fatalf("expected %q rejected", bad)
		}
	}
}

func TestCheckFindsNewReleaseAndVerifiesChecksum(t *testing.T) {
	fakeBin := append([]byte("MZ"), make([]byte, 2048)...)
	sumBytes := sha256.Sum256(fakeBin)
	sumHex := hex.EncodeToString(sumBytes[:])

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/acme/bioplayout/releases/latest":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(githubRelease{
				TagName:     "v8.2.0",
				Name:        "BIO Playout v8.2.0",
				Body:        "Yeni sürüm notları",
				HTMLURL:     srv.URL + "/releases/v8.2.0",
				PublishedAt: "2026-12-27T12:00:00Z",
				Assets: []githubAsset{
					{
						Name:               "BioPlayout-windows-amd64.exe",
						Size:               int64(len(fakeBin)),
						BrowserDownloadURL: srv.URL + "/download/bin",
					},
					{
						Name:               "SHA256SUMS.txt",
						BrowserDownloadURL: srv.URL + "/download/sums",
					},
				},
			})
		case "/download/sums":
			_, _ = w.Write([]byte(sumHex + "  BioPlayout-windows-amd64.exe\n"))
		case "/download/bin":
			_, _ = w.Write(fakeBin)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	svc := NewService(Options{
		Enabled:        true,
		Repo:           "acme/bioplayout",
		CurrentVersion: "v8.0.0",
		APIBaseURL:     srv.URL,
		AssetName:      "BioPlayout-windows-amd64.exe",
	})
	svc.allowAnyHost = true
	svc.skipExec = true

	st, err := svc.Check(context.Background())
	if err != nil {
		t.Fatalf("Check failed: %v", err)
	}
	if !st.UpdateAvailable || st.LatestVersion != "v8.2.0" || st.State != StateAvailable {
		t.Fatalf("unexpected update status: %+v", st)
	}
}
