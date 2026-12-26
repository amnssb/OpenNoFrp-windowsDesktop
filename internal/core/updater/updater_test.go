package updater

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"runtime"
	"sync/atomic"
	"testing"
	"time"
)

func TestFindMatchingAssetExcludesArchives(t *testing.T) {
	name := fmt.Sprintf("opennofrp-server-%s-%s", runtime.GOOS, runtime.GOARCH)
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	assets := []ReleaseAsset{{Name: name + ".zip", BrowserDownloadURL: "archive"}, {Name: name + ".sha256", BrowserDownloadURL: "checksum"}, {Name: name, BrowserDownloadURL: "binary"}}
	var info UpdateInfo
	if got := info.FindMatchingAsset("opennofrp-server", assets); got != "binary" {
		t.Fatalf("selected asset: %s", got)
	}
	if got := info.FindMatchingAsset("opennofrp-server", assets[:2]); got != "" {
		t.Fatalf("selected non-binary asset: %s", got)
	}

	desktopName := fmt.Sprintf("opennofrp-desktop-%s-%s", runtime.GOOS, runtime.GOARCH)
	if runtime.GOOS == "windows" {
		desktopName += ".exe"
	}
	desktopAssets := []ReleaseAsset{
		{Name: desktopName + ".zip", BrowserDownloadURL: "archive"},
		{Name: desktopName, BrowserDownloadURL: "desktop-binary"},
	}
	if got := info.FindMatchingAsset("opennofrp-desktop", desktopAssets); got != "desktop-binary" {
		t.Fatalf("selected desktop asset: %s, want desktop-binary", got)
	}
}

func TestGitHubRepoAndWindowsServiceName(t *testing.T) {
	if GitHubRepo != "amnssb/OpenNoFrp-windowsDesktop" {
		t.Fatalf("GitHubRepo = %q, want amnssb/OpenNoFrp-windowsDesktop", GitHubRepo)
	}
	tests := []struct {
		component string
		want      string
	}{
		{"opennofrp-desktop", WindowsClientServiceName},
		{"opennofrp-client", WindowsClientServiceName},
		{"opennofrp-server", WindowsServerServiceName},
		{"unknown", ""},
	}
	for _, tt := range tests {
		if got := WindowsServiceName(tt.component); got != tt.want {
			t.Errorf("WindowsServiceName(%q) = %q, want %q", tt.component, got, tt.want)
		}
	}
}

func TestCompareVersions(t *testing.T) {
	tests := []struct {
		current string
		latest  string
		want    bool
	}{
		{"v0.1.0", "v0.1.0", false},
		{"v0.1.0", "v0.2.0", true},
		{"0.1.0", "v0.1.0", false},
		{"0.1.0", "v0.2.0", true},
		{"dev", "v1.0.0", true},
		{"v0.4.1", "v0.4.0", false},
		{"v0.9.0", "v0.10.0", true},
		{"v0.4.1-rc.2", "v0.4.1-rc.10", true},
		{"v0.4.1-rc.1", "v0.4.1", true},
		{"v0.4.1", "v0.4.1-rc.1", false},
		{"v0.4.1+build1", "v0.4.1+build2", false},
		{"v0.4.1", "invalid", false},
		{"dev", "invalid", false},
		{"v0.4.1", "v00.5.0", false},
	}

	for _, tt := range tests {
		got := compareVersions(tt.current, tt.latest)
		if got != tt.want {
			t.Errorf("compareVersions(%q, %q) = %v, want %v", tt.current, tt.latest, got, tt.want)
		}
	}
}

func TestVersionProbeTimeoutForOS(t *testing.T) {
	if got := versionProbeTimeoutForOS("windows"); got < 10*time.Second {
		t.Fatalf("windows version probe timeout = %v, want >= 10s", got)
	}
	if got := versionProbeTimeoutForOS("linux"); got != 5*time.Second {
		t.Fatalf("linux version probe timeout = %v, want 5s", got)
	}
}

func TestDownloadAssetToFileFallback(t *testing.T) {
	t.Run("header error fallback", func(t *testing.T) {
		directSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "server error", http.StatusInternalServerError)
		}))
		defer directSrv.Close()

		mirrorContent := []byte("mirror-binary-content-12345")
		mirrorSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			w.Write(mirrorContent)
		}))
		defer mirrorSrv.Close()

		tmpFile, err := os.CreateTemp("", "updater-test-*")
		if err != nil {
			t.Fatal(err)
		}
		defer os.Remove(tmpFile.Name())
		defer tmpFile.Close()

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		err = downloadAssetToFile(ctx, tmpFile, directSrv.URL+"/asset", mirrorSrv.URL+"/")
		if err != nil {
			t.Fatalf("downloadAssetToFile failed: %v", err)
		}

		content, err := os.ReadFile(tmpFile.Name())
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(content, mirrorContent) {
			t.Fatalf("got %q, want %q", string(content), string(mirrorContent))
		}
	})

	t.Run("slow body timeout fallback", func(t *testing.T) {
		directSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			time.Sleep(500 * time.Millisecond)
		}))
		defer directSrv.Close()

		mirrorContent := []byte("mirror-binary-content-from-slow-body")
		mirrorSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			w.Write(mirrorContent)
		}))
		defer mirrorSrv.Close()

		tmpFile, err := os.CreateTemp("", "updater-test-*")
		if err != nil {
			t.Fatal(err)
		}
		defer os.Remove(tmpFile.Name())
		defer tmpFile.Close()

		oldTimeout := directDownloadTimeout
		directDownloadTimeout = 50 * time.Millisecond
		defer func() { directDownloadTimeout = oldTimeout }()

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		err = downloadAssetToFile(ctx, tmpFile, directSrv.URL+"/asset", mirrorSrv.URL+"/")
		if err != nil {
			t.Fatalf("downloadAssetToFile failed: %v", err)
		}

		content, err := os.ReadFile(tmpFile.Name())
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(content, mirrorContent) {
			t.Fatalf("got %q, want %q", string(content), string(mirrorContent))
		}
	})

	t.Run("http 404 does not trigger mirror fallback", func(t *testing.T) {
		directSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.NotFound(w, r)
		}))
		defer directSrv.Close()

		var mirrorHits atomic.Int32
		mirrorSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mirrorHits.Add(1)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("should-not-be-used"))
		}))
		defer mirrorSrv.Close()

		tmpFile, err := os.CreateTemp("", "updater-test-404-*")
		if err != nil {
			t.Fatal(err)
		}
		defer os.Remove(tmpFile.Name())
		defer tmpFile.Close()

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		err = downloadAssetToFile(ctx, tmpFile, directSrv.URL+"/missing", mirrorSrv.URL+"/")
		if !isHTTPNotFound(err) {
			t.Fatalf("expected 404 error, got %v", err)
		}
		if hits := mirrorHits.Load(); hits != 0 {
			t.Fatalf("mirror was hit %d times on 404, want 0", hits)
		}
	})
}

func TestResolveWindowsProxyURLAndOverride(t *testing.T) {
	httpsTarget, _ := url.Parse("https://api.github.com/repos/amnssb/OpenNoFrp-windowsDesktop/releases/latest")
	httpTarget, _ := url.Parse("http://example.com/file")
	localTarget, _ := url.Parse("http://localhost:8080/health")
	loopbackTarget, _ := url.Parse("https://127.0.0.1:9000/test")
	intranetTarget, _ := url.Parse("http://intranet/api")

	t.Run("single host proxy", func(t *testing.T) {
		got, err := resolveWindowsProxyURL(httpsTarget, "127.0.0.1:7897", "")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got == nil || got.String() != "http://127.0.0.1:7897" {
			t.Fatalf("got %v, want http://127.0.0.1:7897", got)
		}

		got2, err := resolveWindowsProxyURL(httpsTarget, "http://127.0.0.1:7897", "")
		if err != nil || got2 == nil || got2.String() != "http://127.0.0.1:7897" {
			t.Fatalf("got %v, err=%v", got2, err)
		}
	})

	t.Run("scheme mapped proxy", func(t *testing.T) {
		spec := "http=1.2.3.4:80;https=127.0.0.1:7897"
		gotHTTPS, err := resolveWindowsProxyURL(httpsTarget, spec, "")
		if err != nil || gotHTTPS == nil || gotHTTPS.String() != "http://127.0.0.1:7897" {
			t.Fatalf("https got %v (err=%v), want http://127.0.0.1:7897", gotHTTPS, err)
		}
		gotHTTP, err := resolveWindowsProxyURL(httpTarget, spec, "")
		if err != nil || gotHTTP == nil || gotHTTP.String() != "http://1.2.3.4:80" {
			t.Fatalf("http got %v (err=%v), want http://1.2.3.4:80", gotHTTP, err)
		}
	})

	t.Run("ProxyOverride local and loopback bypass", func(t *testing.T) {
		override := "<local>;127.0.0.1;*.internal.corp"
		for _, u := range []*url.URL{localTarget, loopbackTarget, intranetTarget} {
			got, err := resolveWindowsProxyURL(u, "127.0.0.1:7897", override)
			if err != nil {
				t.Fatalf("unexpected error for %s: %v", u, err)
			}
			if got != nil {
				t.Fatalf("expected bypass (nil) for %s, got %v", u, got)
			}
		}
		wildTarget, _ := url.Parse("https://api.internal.corp/v1")
		if got, err := resolveWindowsProxyURL(wildTarget, "127.0.0.1:7897", override); err != nil || got != nil {
			t.Fatalf("expected wildcard bypass for %s, got %v (err=%v)", wildTarget, got, err)
		}
		if got, err := resolveWindowsProxyURL(httpsTarget, "127.0.0.1:7897", override); err != nil || got == nil {
			t.Fatalf("expected proxy for %s, got %v (err=%v)", httpsTarget, got, err)
		}
	})

	t.Run("systemProxyFunc prefers env over windows registry", func(t *testing.T) {
		oldReader := windowsProxyConfigReader
		oldEnvProxy := envProxyFunc
		windowsProxyConfigReader = func() (bool, string, string) {
			return true, "127.0.0.1:7897", ""
		}
		envProxyFunc = func(req *http.Request) (*url.URL, error) {
			return url.Parse("http://10.0.0.2:3128")
		}
		defer func() {
			windowsProxyConfigReader = oldReader
			envProxyFunc = oldEnvProxy
		}()

		req, _ := http.NewRequest(http.MethodGet, httpsTarget.String(), nil)
		got, err := systemProxyFunc(req)
		if err != nil || got == nil || got.String() != "http://10.0.0.2:3128" {
			t.Fatalf("got %v (err=%v), want http://10.0.0.2:3128", got, err)
		}
	})
}

func TestFetchLatestRelease_403FallbackToWebRedirect(t *testing.T) {
	apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "API rate limit exceeded", http.StatusForbidden)
	}))
	defer apiSrv.Close()

	var webBase string
	webSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/"+GitHubRepo+"/releases/latest" {
			http.Redirect(w, r, webBase+"/"+GitHubRepo+"/releases/tag/v1.9.0", http.StatusFound)
			return
		}
		http.NotFound(w, r)
	}))
	defer webSrv.Close()
	webBase = webSrv.URL

	oldAPI, oldWeb := githubAPIBaseURL, githubWebBaseURL
	oldReader := windowsProxyConfigReader
	githubAPIBaseURL = apiSrv.URL
	githubWebBaseURL = webSrv.URL
	windowsProxyConfigReader = func() (bool, string, string) { return false, "", "" }
	t.Setenv("HTTP_PROXY", "")
	t.Setenv("HTTPS_PROXY", "")
	defer func() {
		githubAPIBaseURL = oldAPI
		githubWebBaseURL = oldWeb
		windowsProxyConfigReader = oldReader
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	rel, err := fetchLatestRelease(ctx)
	if err != nil {
		t.Fatalf("fetchLatestRelease failed: %v", err)
	}
	if rel.TagName != "v1.9.0" {
		t.Fatalf("TagName = %q, want v1.9.0", rel.TagName)
	}
	wantHTML := webSrv.URL + "/" + GitHubRepo + "/releases/tag/v1.9.0"
	if rel.HTMLURL != wantHTML {
		t.Fatalf("HTMLURL = %q, want %q", rel.HTMLURL, wantHTML)
	}
	var info UpdateInfo
	dlURL := info.FindMatchingAsset("opennofrp-desktop", rel.Assets)
	if dlURL == "" || !bytes.Contains([]byte(dlURL), []byte("/releases/download/v1.9.0/")) {
		t.Fatalf("unexpected desktop asset URL: %q", dlURL)
	}
}
