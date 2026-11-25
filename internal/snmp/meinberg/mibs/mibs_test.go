package mibs

import (
	"archive/zip"
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

const (
	archiveName   = "meinberg-mibs.zip"
	archiveSHA256 = "ab8574fbad7055419b3f69b09b26f9b231a56649b8dcb8e436322805863b9363"
	fixturePath   = "../testdata/lantime-m400-fw7.10.walk"
)

// The official download location of the archive (SOURCE.md).
const archiveURL = "https://www.meinberg.de/download/firmware/lantime/snmp/meinberg-mibs.zip"

// downloadEnv enables the "official" subtest of TestArchiveHash, which
// re-downloads the archive from archiveURL. Only the weekly MIB-check
// workflow sets it; every other test run stays offline.
const downloadEnv = "TICKTRACE_MIB_DOWNLOAD"

// maxArchiveBytes bounds the download (the archive is about 70 kB).
const maxArchiveBytes = 32 << 20

// userAgent is sent with the download: the server answers Go's default
// "Go-http-client/1.1" with 403 Forbidden (observed 2026-11-24).
const userAgent = "ticktrace-mib-check"

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// fetchArchive downloads url and returns the body. Anything but 200 OK, or a
// body larger than limit bytes, is an error.
func fetchArchive(ctx context.Context, client *http.Client, url string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", userAgent)
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GET %s: %s", url, resp.Status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("GET %s: body larger than %d bytes", url, limit)
	}
	return data, nil
}

func TestArchiveHash(t *testing.T) {
	t.Run("committed", func(t *testing.T) {
		data, err := os.ReadFile(filepath.Join("official", archiveName))
		require.NoError(t, err)
		require.Equal(t, archiveSHA256, sha256Hex(data))
	})

	// Weekly check: the archive at the official URL must still
	// have the committed hash. A change means Meinberg published new MIBs,
	// which have to be reviewed, committed and regenerated.
	t.Run("official", func(t *testing.T) {
		if os.Getenv(downloadEnv) != "1" {
			t.Skipf("set %s=1 to re-download %s", downloadEnv, archiveURL)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		data, err := fetchArchive(ctx, http.DefaultClient, archiveURL, maxArchiveBytes)
		require.NoError(t, err)
		require.Equal(t, archiveSHA256, sha256Hex(data),
			"the official Meinberg MIB archive changed: review the new archive, update official/, SOURCE.md and archiveSHA256, then regenerate")
	})
}

func TestFetchArchive(t *testing.T) {
	body := []byte("archive bytes")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok":
			if r.UserAgent() != userAgent {
				http.Error(w, "forbidden", http.StatusForbidden)
				return
			}
			_, _ = w.Write(body)
		case "/big":
			_, _ = w.Write(make([]byte, 65))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	ctx := context.Background()

	got, err := fetchArchive(ctx, srv.Client(), srv.URL+"/ok", 64)
	require.NoError(t, err)
	require.Equal(t, body, got)
	require.NotEqual(t, archiveSHA256, sha256Hex(got), "a changed archive must not match the committed hash")

	_, err = fetchArchive(ctx, srv.Client(), srv.URL+"/missing", 64)
	require.ErrorContains(t, err, "404")

	_, err = fetchArchive(ctx, srv.Client(), srv.URL+"/big", 64)
	require.ErrorContains(t, err, "larger than 64 bytes")

	got, err = fetchArchive(ctx, srv.Client(), srv.URL+"/ok", int64(len(body)))
	require.NoError(t, err, "a body of exactly the limit is accepted")
	require.Equal(t, body, got)
}

func TestExtractedFilesMatchArchive(t *testing.T) {
	zr, err := zip.OpenReader(filepath.Join("official", archiveName))
	require.NoError(t, err)
	defer zr.Close()

	want := map[string]bool{archiveName: true}
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		name := path.Base(f.Name)
		require.False(t, want[name], "duplicate base name in archive: %s", name)
		want[name] = true

		rc, err := f.Open()
		require.NoError(t, err)
		content, err := io.ReadAll(rc)
		rc.Close()
		require.NoError(t, err)

		onDisk, err := os.ReadFile(filepath.Join("official", name))
		require.NoError(t, err, name)
		require.Equal(t, content, onDisk, "content mismatch: %s", name)
	}

	entries, err := os.ReadDir("official")
	require.NoError(t, err)
	for _, e := range entries {
		require.True(t, want[e.Name()], "unexpected file in official/: %s", e.Name())
	}
}

func TestFixtureHasNoUnredactedValues(t *testing.T) {
	f, err := os.Open(fixturePath)
	require.NoError(t, err)
	defer f.Close()

	want := map[string]string{
		".1.3.6.1.2.1.1.4.0": "admin@example.org",
		".1.3.6.1.2.1.1.5.0": "ntp.example.org",
		".1.3.6.1.2.1.1.6.0": "Example Location",
	}
	got := map[string]string{}

	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 1<<20), 1<<20)
	for sc.Scan() {
		line := sc.Text()
		require.False(t, strings.HasPrefix(line, ".1.3.6.1.4.1.5597.30.1."), "config subtree line present: %s", line)
		oid, val, ok := strings.Cut(line, " = STRING: ")
		if ok {
			if _, tracked := want[oid]; tracked {
				got[oid] = val
			}
		}
	}
	require.NoError(t, sc.Err())
	require.Equal(t, want, got)
}
