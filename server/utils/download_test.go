package utils

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestBuildRemoteDownloadScriptUsesUniqueTemporaryFile(t *testing.T) {
	script := BuildRemoteDownloadScript(
		"https://example.test/image.tar",
		"/var/lib/oneclickvirt/image.tar.tmp",
		"/var/lib/oneclickvirt/image.tar",
	)
	for _, fragment := range []string{
		`tmp_base='/var/lib/oneclickvirt/image.tar.tmp'`,
		`tmp="$(mktemp "${tmp_base}.XXXXXX")"`,
		`finish() {`,
		`printf 'TEMP_SCRIPT_FAILED\n' > "${MARKER_FILE:-$0.marker}"`,
		`trap finish 0`,
		`rm -f -- "$tmp" 2>/dev/null || true`,
		`mv -f "$tmp" "$dst"`,
		`echo TEMP_SCRIPT_OK > "${MARKER_FILE:-$0.marker}"`,
	} {
		if !strings.Contains(script, fragment) {
			t.Fatalf("download script missing %q:\n%s", fragment, script)
		}
	}
	if strings.Contains(script, `tmp='/var/lib/oneclickvirt/image.tar.tmp'`) {
		t.Fatalf("download script reverted to a shared fixed temporary path:\n%s", script)
	}
	if !strings.HasPrefix(script, "#!/bin/sh\n") {
		t.Fatalf("generated download script must use the portable shell interpreter: %s", script)
	}
	check := exec.Command("sh", "-n")
	check.Stdin = strings.NewReader(script)
	if output, err := check.CombinedOutput(); err != nil {
		t.Fatalf("generated download script is not valid bash: %v\n%s\n%s", err, output, script)
	}
}

func TestBuildRemoteDownloadScriptRunsWithPortableShellAndWgetFallback(t *testing.T) {
	directory := t.TempDir()
	bin := filepath.Join(directory, "bin")
	if err := os.Mkdir(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	// Force the first method to fail and make the POSIX wget fallback write a
	// deterministic payload without depending on the network in unit tests.
	if err := os.WriteFile(filepath.Join(bin, "curl"), []byte("#!/bin/sh\nexit 127\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	wget := "#!/bin/sh\nout=''\nwhile [ \"$#\" -gt 0 ]; do\n  if [ \"$1\" = '-O' ]; then shift; out=$1; fi\n  shift\ndone\nprintf portable-download > \"$out\"\n"
	if err := os.WriteFile(filepath.Join(bin, "wget"), []byte(wget), 0o755); err != nil {
		t.Fatal(err)
	}
	tmpPath := filepath.Join(directory, "payload.txt.tmp")
	dstPath := filepath.Join(directory, "payload.txt")
	markerPath := filepath.Join(directory, "payload.marker")
	logPath := filepath.Join(directory, "payload.log")
	scriptPath := filepath.Join(directory, "download.sh")
	script := BuildRemoteDownloadScript("https://example.test/payload", tmpPath, dstPath)
	// StandardExtendedPath is deliberately prepended by the production script;
	// put the test doubles first while retaining the system utilities.
	script = strings.Replace(script,
		"export PATH='"+StandardExtendedPath+"'",
		"export PATH='"+bin+":"+StandardExtendedPath+"'", 1)
	if err := os.WriteFile(scriptPath, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	command := exec.Command("sh", scriptPath)
	command.Env = append(os.Environ(), "MARKER_FILE="+markerPath, "LOG_FILE="+logPath)
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("generated POSIX download script failed: %v\n%s", err, output)
	}
	marker, err := os.ReadFile(markerPath)
	if err != nil || strings.TrimSpace(string(marker)) != "TEMP_SCRIPT_OK" {
		t.Fatalf("success marker = %q, err=%v", marker, err)
	}
	payload, err := os.ReadFile(dstPath)
	if err != nil || string(payload) != "portable-download" {
		t.Fatalf("downloaded payload = %q, err=%v", payload, err)
	}
}

func TestBuildRemoteDownloadScriptSwitchesSourceBeforeRetrying(t *testing.T) {
	if _, err := exec.LookPath("curl"); err != nil {
		t.Skip("curl unavailable")
	}
	var mu sync.Mutex
	var requests []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests = append(requests, r.URL.Path)
		mu.Unlock()
		switch r.URL.Path {
		case "/mirror/image":
			w.Header().Set("Content-Length", "1024")
			_, _ = w.Write([]byte("partial"))
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		case "/cdn/image":
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
		default:
			_, _ = w.Write([]byte("upstream-image"))
		}
	}))
	defer server.Close()

	t.Setenv("ONECLICKVIRT_IMAGE_MIRROR_URL", server.URL+"/mirror")
	directory := t.TempDir()
	dst := filepath.Join(directory, "image")
	marker := filepath.Join(directory, "marker")
	script := BuildRemoteDownloadScriptWithFallback(
		[]string{server.URL + "/mirror/image", server.URL + "/cdn/image", server.URL + "/image"},
		dst+".tmp", dst,
	)
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, "sh")
	command.Stdin = strings.NewReader(script)
	command.Env = append(os.Environ(), "MARKER_FILE="+marker, "NO_PROXY=127.0.0.1", "DUFS_MIRROR_IDLE_TIMEOUT=1")
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("download returned %v:\n%s", err, output)
	}
	mu.Lock()
	got := slices.Clone(requests)
	mu.Unlock()
	if want := []string{"/mirror/image", "/cdn/image", "/image"}; !slices.Equal(got, want) {
		t.Fatalf("request order %v, want %v", got, want)
	}
	if data, err := os.ReadFile(dst); err != nil || string(data) != "upstream-image" {
		t.Fatalf("downloaded file = %q, err=%v", data, err)
	}
	if data, err := os.ReadFile(marker); err != nil || strings.TrimSpace(string(data)) != "TEMP_SCRIPT_OK" {
		t.Fatalf("success marker = %q, err=%v", data, err)
	}
}

func TestArchiveDownloadSkipsPointersAndInvalidHashes(t *testing.T) {
	if _, e := exec.LookPath("sha256sum"); e != nil {
		t.Skip("needs sha256sum")
	}
	dir := t.TempDir()
	dst := filepath.Join(dir, "installer.iso.7z")
	valid := []byte("7z\xbc\xaf\x27\x1cfixture")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/pointer":
			_, _ = w.Write([]byte("version https://git-lfs.github.com/spec/v1\noid sha256:dummy"))
		case "/html":
			_, _ = w.Write([]byte("<html>error</html>"))
		case "/wrong":
			_, _ = w.Write(append(valid, '!'))
		default:
			_, _ = w.Write(valid)
		}
	}))
	defer srv.Close()
	for _, pin := range []bool{false, true} {
		urls := []string{srv.URL + "/pointer", srv.URL + "/html"}
		if pin {
			urls = append(urls, srv.URL+"/wrong")
		}
		urls = append(urls, srv.URL+"/valid")
		script := BuildRemoteDownloadScriptWithFallback(urls, dst+".tmp", dst)
		if pin {
			real := MacOSInstallerSHA256(macOSReleasePrefix + "sonoma.iso.7z")
			script = BuildRemoteDownloadScriptWithFallback(append(urls, macOSReleasePrefix+"sonoma.iso.7z"), dst+".tmp", dst)
			script = strings.ReplaceAll(script, macOSReleasePrefix+"sonoma.iso.7z", srv.URL+"/wrong")
			script = strings.ReplaceAll(script, real, fmt.Sprintf("%x", sha256.Sum256(valid)))
		}
		cmd := exec.Command("sh")
		cmd.Stdin = strings.NewReader(script)
		cmd.Env = append(os.Environ(), "MARKER_FILE="+dst+".marker", "NO_PROXY=127.0.0.1")
		out, e := cmd.CombinedOutput()
		if e != nil || !strings.Contains(string(out), "HTML/error page") || pin && !strings.Contains(string(out), "SHA-256 mismatch") {
			t.Fatalf("%v: %s", e, out)
		}
		if got, e := os.ReadFile(dst); e != nil || string(got) != string(valid) {
			t.Fatalf("invalid archive %q %v", got, e)
		}
	}
}
