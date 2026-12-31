package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/PiDmitrius/klax/internal/config"
	"github.com/PiDmitrius/klax/internal/durable"
	"github.com/PiDmitrius/klax/internal/httpclient"
	"github.com/PiDmitrius/klax/internal/pathutil"
	"github.com/PiDmitrius/klax/internal/timing"
)

var versionRe = regexp.MustCompile(`(const version = ")(\d+)\.(\d+)\.(\d+)(")`)

func bumpPatchTo(srcDir string, logw io.Writer) (string, error) {
	path, err := filepath.EvalSymlinks(filepath.Join(srcDir, "cmd", "klax", "main.go"))
	if err != nil {
		return "", err
	}
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	m := versionRe.FindSubmatchIndex(data)
	if m == nil {
		return "", fmt.Errorf("version string not found in %s", path)
	}
	patch, _ := strconv.Atoi(string(data[m[8]:m[9]]))
	newVersion := fmt.Sprintf("%s%s.%s.%d%s",
		string(data[m[2]:m[3]]),
		string(data[m[4]:m[5]]),
		string(data[m[6]:m[7]]),
		patch+1,
		string(data[m[10]:m[11]]),
	)
	updated := make([]byte, 0, len(data)+4)
	updated = append(updated, data[:m[0]]...)
	updated = append(updated, newVersion...)
	updated = append(updated, data[m[1]:]...)
	newNumber := fmt.Sprintf("%s.%s.%d", string(data[m[4]:m[5]]), string(data[m[6]:m[7]]), patch+1)
	if err := durable.WriteFile(path, updated, info.Mode().Perm()); err != nil {
		return "", err
	}
	fmt.Fprintf(logw, "version: %s.%s.%d → %s\n",
		string(data[m[4]:m[5]]), string(data[m[6]:m[7]]), patch,
		newNumber)
	return newNumber, nil
}

const repo = "PiDmitrius/klax"

var (
	apiClient      = &http.Client{Timeout: timing.RequestTimeout}
	downloadClient = &http.Client{}
)

// latestTag returns the latest release tag (e.g. "v1.2.3") via GitHub redirect.
func latestTag() (string, error) {
	client := &http.Client{
		Timeout: timing.RequestTimeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	resp, err := client.Head("https://github.com/" + repo + "/releases/latest")
	if err != nil {
		return "", err
	}
	resp.Body.Close()
	loc := resp.Header.Get("Location")
	if loc == "" {
		return "", fmt.Errorf("no releases found")
	}
	parts := strings.Split(loc, "/")
	tag := parts[len(parts)-1]
	if !strings.HasPrefix(tag, "v") {
		return "", fmt.Errorf("unexpected tag format: %s", tag)
	}
	return tag, nil
}

func downloadReleaseTo(tag string, out io.Writer) (string, error) {
	arch := runtime.GOARCH
	name := fmt.Sprintf("klax-%s-linux-%s", tag, arch)
	url := fmt.Sprintf("https://github.com/%s/releases/download/%s/%s", repo, tag, name)

	fmt.Fprintf(out, "downloading %s...\n", name)
	resp, err := httpclient.GetDownload(downloadClient, url)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return "", fmt.Errorf("download failed: %s", resp.Status)
	}

	tmp, err := os.CreateTemp("", "klax-update-*")
	if err != nil {
		return "", err
	}
	if _, err := io.Copy(tmp, resp.Body); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return "", err
	}
	tmp.Close()
	os.Chmod(tmp.Name(), 0755)
	return tmp.Name(), nil
}

func runUpdate() {
	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintf(os.Stderr, "cannot load config: %v\nRun 'klax setup' first.\n", err)
		os.Exit(1)
	}

	if res := performUpdate(context.Background(), cfg.SourceDir, os.Stdout); !res.OK {
		fmt.Fprintln(os.Stderr, res.Message)
		os.Exit(1)
	}
}

func runReinstall() {
	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintf(os.Stderr, "cannot load config: %v\nRun 'klax setup' first.\n", err)
		os.Exit(1)
	}
	if cfg.SourceDir == "" {
		fmt.Fprintln(os.Stderr, "reinstall requires source_dir")
		os.Exit(1)
	}
	if res := performSourceReinstall(context.Background(), cfg.SourceDir, os.Stdout); !res.OK {
		fmt.Fprintln(os.Stderr, res.Message)
		os.Exit(1)
	}
}

type updateResult struct {
	OK      bool
	Version string
	Message string
}

// performUpdate is the shared update engine for the CLI and UI. It never exits
// the process; install only writes the normal restart marker.
func performUpdate(ctx context.Context, srcDir string, out io.Writer) updateResult {
	if srcDir == "" {
		tag, err := latestTag()
		if err != nil {
			return updateResult{Message: fmt.Sprintf("cannot get latest version: %v", err)}
		}
		fmt.Fprintf(out, "latest: %s (current: %s)\n", tag, version)
		return performReleaseUpdate(ctx, tag, out)
	}

	newVersion, err := bumpPatchTo(srcDir, out)
	if err != nil {
		return updateResult{Message: fmt.Sprintf("version bump failed: %v", err)}
	}
	return performSourceInstall(ctx, srcDir, newVersion, out)
}

func performReleaseUpdate(ctx context.Context, tag string, out io.Writer) updateResult {
	if !readsCurrentData(tag) {
		return updateResult{Message: fmt.Sprintf("%s cannot read the current data; going back below %s needs a copy of the data dir taken with that release", tag, oldestDataRelease)}
	}
	binPath, err := downloadReleaseTo(tag, out)
	if err != nil {
		return updateResult{Message: fmt.Sprintf("download failed: %v", err)}
	}
	defer os.Remove(binPath)
	return performArtifactInstall(ctx, binPath, strings.TrimPrefix(tag, "v"), out)
}

func performSourceReinstall(ctx context.Context, srcDir string, out io.Writer) updateResult {
	return performSourceInstall(ctx, srcDir, version, out)
}

func performSourceInstall(ctx context.Context, srcDir, artifactVersion string, out io.Writer) updateResult {
	fmt.Fprintf(out, "building in %s...\n", pathutil.TildePathsInText(srcDir))
	tmp, err := os.CreateTemp("", "klax-local-*")
	if err != nil {
		return updateResult{Message: fmt.Sprintf("build temp failed: %v", err)}
	}
	binPath := tmp.Name()
	tmp.Close()
	os.Remove(binPath)
	defer os.Remove(binPath)
	if err := runUpdateCommand(ctx, out, srcDir, "go", "build", "-o", binPath, "./cmd/klax"); err != nil {
		return updateResult{Message: fmt.Sprintf("build failed: %v", err)}
	}
	return performArtifactInstall(ctx, binPath, artifactVersion, out)
}

func performArtifactInstall(ctx context.Context, binPath, artifactVersion string, out io.Writer) updateResult {
	if err := runUpdateCommand(ctx, out, "", binPath, "install"); err != nil {
		return updateResult{Message: fmt.Sprintf("install failed: %v", err)}
	}
	fmt.Fprintln(out, "daemon will restart via marker")
	return updateResult{OK: true, Version: artifactVersion, Message: "Установлено, перезапуск будет выполнен после завершения текущих задач"}
}

// runUpdateCommand runs a step of an update. Its error carries the last line of the output: the web UI
// and the messengers show nothing else of it.
func runUpdateCommand(ctx context.Context, out io.Writer, dir, name string, args ...string) error {
	var said bytes.Buffer
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.Stdout = io.MultiWriter(out, &said)
	cmd.Stderr = cmd.Stdout
	err := cmd.Run()
	if last := lastLine(said.String()); err != nil && last != "" {
		return fmt.Errorf("%w: %s", err, last)
	}
	return err
}

// parseVersion extracts major, minor, patch from "v0.4.39" or "0.5.11".
func parseVersion(s string) (major, minor, patch int, ok bool) {
	s = strings.TrimPrefix(s, "v")
	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return
	}
	major, e1 := strconv.Atoi(parts[0])
	minor, e2 := strconv.Atoi(parts[1])
	patch, e3 := strconv.Atoi(parts[2])
	ok = e1 == nil && e2 == nil && e3 == nil
	return
}

// versionLess returns true if a < b.
func versionLess(a, b string) bool {
	a1, a2, a3, ok1 := parseVersion(a)
	b1, b2, b3, ok2 := parseVersion(b)
	if !ok1 || !ok2 {
		return a < b
	}
	if a1 != b1 {
		return a1 < b1
	}
	if a2 != b2 {
		return a2 < b2
	}
	return a3 < b3
}

type releaseInfo struct {
	Tag         string `json:"tag_name"`
	PublishedAt string `json:"published_at"` // "2026-04-09T11:17:22Z"
	URL         string `json:"html_url"`
}

// oldestDataRelease is the oldest release that reads the current data format: an older one would
// silently drop the session ids and fields of sessions.json on its first save. Older releases are
// neither listed nor installed; going back below it means restoring a copy of the data dir.
const oldestDataRelease = "v0.9.0"

func readsCurrentData(tag string) bool { return !versionLess(tag, oldestDataRelease) }

// fetchReleases lists the releases that can run on the current data, newest first.
func fetchReleases() ([]releaseInfo, error) {
	var all []releaseInfo
	for page := 1; page <= 10; page++ {
		releases, err := fetchReleasePage(page)
		if err != nil {
			return nil, err
		}
		if len(releases) == 0 {
			break
		}
		for _, r := range releases {
			if readsCurrentData(r.Tag) {
				all = append(all, r)
			}
		}
	}
	return all, nil
}

func fetchReleasePage(page int) ([]releaseInfo, error) {
	url := fmt.Sprintf("https://api.github.com/repos/%s/releases?per_page=100&page=%d", repo, page)
	resp, err := apiClient.Get(url)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	var releases []releaseInfo
	if err := json.Unmarshal(body, &releases); err != nil {
		return nil, err
	}
	return releases, nil
}

// releaseAge formats "2026-04-09T11:17:22Z" as relative time using timeAgo.
func releaseAge(published string) string {
	t, err := time.Parse(time.RFC3339, published)
	if err != nil {
		return ""
	}
	return timeAgo(t)
}

// updateText returns a menu: build from source + available release versions.
func updateText() (string, error) {
	releases, err := fetchReleases()
	if err != nil {
		return "", err
	}

	current := "v" + version
	var sb strings.Builder
	fmt.Fprintf(&sb, "Текущая: %s\n\n", current)
	limit := 10
	if len(releases) < limit {
		limit = len(releases)
	}
	for _, r := range releases[:limit] {
		alias := strings.ReplaceAll(strings.TrimPrefix(r.Tag, "v"), ".", "_")
		date := releaseAge(r.PublishedAt)
		mark := ""
		if r.Tag == current {
			mark = " ✅"
		}
		fmt.Fprintf(&sb, "/v_%s <a href=\"%s\">%s</a> %s%s\n", alias, r.URL, r.Tag, date, mark)
	}
	return sb.String(), nil
}

// tagFromAlias converts "0_4_39" back to "v0.4.39".
func tagFromAlias(alias string) string {
	return "v" + strings.ReplaceAll(alias, "_", ".")
}

// runFallback installs a specific release version.
func runFallback() {
	// Called from CLI: klax fallback [tag]
	// Without args, just print available versions.
	tag := ""
	if len(os.Args) > 2 {
		tag = os.Args[2]
	}
	if tag == "" {
		text, err := updateText()
		if err != nil {
			fmt.Fprintf(os.Stderr, "cannot list releases: %v\n", err)
			os.Exit(1)
		}
		fmt.Println(text)
		return
	}

	if !strings.HasPrefix(tag, "v") {
		tag = "v" + tag
	}
	fmt.Printf("installing %s...\n", tag)
	if res := performReleaseUpdate(context.Background(), tag, os.Stdout); !res.OK {
		fmt.Fprintln(os.Stderr, res.Message)
		os.Exit(1)
	}
}
