// Adapted from egoist/mygo-music (AGPL-3.0).
package plugin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"gosonic/internal/netutil"
)

// Origin records which GitHub repository and version a plugin was installed from.
type Origin struct {
	Repo    string `json:"repo"`
	Version string `json:"version"`
}

// Release describes a downloadable GitHub release or branch commit.
type Release struct {
	Repo    string
	Version string
	url     string
}

// ErrNoRepo indicates no public GitHub repository matched.
var ErrNoRepo = errors.New("no such public repository on GitHub")

var (
	githubAPI     = "https://api.github.com"
	installClient = netutil.NewClient(10 * time.Minute)
	repoName      = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)
	pluginName    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]*$`)
)

// ParseRepo parses owner/repo or a GitHub URL into canonical owner/repo form.
func ParseRepo(in string) (string, error) {
	s := strings.TrimSpace(in)
	if rest, ok := cutPrefixFold(s, "git@github.com:"); ok {
		s = rest
	} else {
		if rest, ok := cutPrefixFold(s, "https://"); ok {
			s = rest
		} else if rest, ok := cutPrefixFold(s, "http://"); ok {
			s = rest
		}
		if rest, ok := cutPrefixFold(s, "www."); ok {
			s = rest
		}
		if rest, ok := cutPrefixFold(s, "github.com/"); ok {
			rest, _, _ = strings.Cut(rest, "#")
			rest, _, _ = strings.Cut(rest, "?")
			if parts := strings.SplitN(rest, "/", 3); len(parts) == 3 {
				rest = parts[0] + "/" + parts[1]
			}
			s = rest
		}
	}
	s = strings.TrimSuffix(strings.TrimSuffix(s, "/"), ".git")
	if !repoName.MatchString(s) || strings.Contains(s, "..") {
		return "", fmt.Errorf("not a GitHub repository: %s", strings.TrimSpace(in))
	}
	return s, nil
}

func cutPrefixFold(s, prefix string) (string, bool) {
	if len(s) >= len(prefix) && strings.EqualFold(s[:len(prefix)], prefix) {
		return s[len(prefix):], true
	}
	return s, false
}

var (
	githubToken  = sync.OnceValue(findGitHubToken)
	tokenRefused atomic.Bool
)

func findGitHubToken() string {
	for _, name := range []string{"GITHUB_TOKEN", "GH_TOKEN"} {
		if t := strings.TrimSpace(os.Getenv(name)); t != "" {
			return t
		}
	}
	gh, err := exec.LookPath("gh")
	if err != nil {
		for _, path := range []string{"/opt/homebrew/bin/gh", "/usr/local/bin/gh"} {
			if _, err := os.Stat(path); err == nil {
				gh = path
				break
			}
		}
	}
	if gh == "" {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, gh, "auth", "token", "--hostname", "github.com")
	hideConsole(cmd)
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func withToken() bool { return !tokenRefused.Load() && githubToken() != "" }

func githubSend(url, accept string) (*http.Response, error) {
	token := ""
	if strings.HasPrefix(url, githubAPI+"/") && withToken() {
		token = githubToken()
	}
	for {
		req, err := http.NewRequest(http.MethodGet, url, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", "gosonic")
		if accept != "" {
			req.Header.Set("Accept", accept)
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		res, err := installClient.Do(req)
		if err != nil || token == "" || res.StatusCode != http.StatusUnauthorized {
			return res, err
		}
		res.Body.Close()
		slog.Warn("GitHub refused the token; continuing without it")
		tokenRefused.Store(true)
		token = ""
	}
}

func githubGet(path string, out any) (int, error) {
	res, err := githubSend(githubAPI+path, "application/vnd.github+json")
	if err != nil {
		return 0, err
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case http.StatusOK:
		return res.StatusCode, json.NewDecoder(res.Body).Decode(out)
	case http.StatusNotFound:
		return res.StatusCode, nil
	case http.StatusForbidden, http.StatusTooManyRequests:
		return res.StatusCode, errors.New("GitHub rate limit exceeded; try again later")
	}
	return res.StatusCode, fmt.Errorf("GitHub answered %s", res.Status)
}

// Latest resolves the latest GitHub release or default branch commit of repo.
func Latest(repo string) (*Release, error) {
	var rel struct {
		Tag    string `json:"tag_name"`
		Zip    string `json:"zipball_url"`
		Assets []struct {
			Name string `json:"name"`
			URL  string `json:"browser_download_url"`
			API  string `json:"url"`
		} `json:"assets"`
	}
	status, err := githubGet("/repos/"+repo+"/releases/latest", &rel)
	if err != nil {
		return nil, err
	}
	if status == http.StatusOK {
		names := make([]string, len(rel.Assets))
		for i, a := range rel.Assets {
			names[i] = a.Name
		}
		u := rel.Zip
		if at := pickAsset(names, runtime.GOOS, runtime.GOARCH); at >= 0 {
			u = rel.Assets[at].URL
			if withToken() && rel.Assets[at].API != "" {
				u = rel.Assets[at].API
			}
		}
		return &Release{Repo: repo, Version: rel.Tag, url: u}, nil
	}
	var commit struct {
		SHA string `json:"sha"`
	}
	status, err = githubGet("/repos/"+repo+"/commits/HEAD", &commit)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK || commit.SHA == "" {
		return nil, ErrNoRepo
	}
	return &Release{
		Repo:    repo,
		Version: commit.SHA[:min(len(commit.SHA), 12)],
		url:     githubAPI + "/repos/" + repo + "/zipball/" + commit.SHA,
	}, nil
}

func pickAsset(names []string, goos, goarch string) int {
	platforms := []string{"darwin", "linux", "windows"}
	general := -1
	for i, name := range names {
		n := strings.ToLower(name)
		if !strings.HasSuffix(n, ".zip") {
			continue
		}
		if strings.Contains(n, goos) && strings.Contains(n, goarch) {
			return i
		}
		other := false
		for _, p := range platforms {
			other = other || strings.Contains(n, p)
		}
		if !other && general < 0 {
			general = i
		}
	}
	return general
}

func downloadArchive(url, path string) error {
	accept := ""
	if strings.Contains(url, "/releases/assets/") {
		accept = "application/octet-stream"
	}
	res, err := githubSend(url, accept)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("downloading the plugin: %s", res.Status)
	}
	n, err := writeLimitedFile(res.Body, path, 0o644, maxArchive)
	if err != nil {
		return err
	}
	if n > maxArchive {
		return errors.New("the plugin's archive is too large")
	}
	return nil
}

func writeLimitedFile(in io.Reader, to string, perm os.FileMode, limit int64) (int64, error) {
	out, err := os.OpenFile(to, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm)
	if err != nil {
		return 0, err
	}
	defer out.Close()
	n, err := io.Copy(out, io.LimitReader(in, limit+1))
	if err != nil {
		return n, err
	}
	return n, out.Close()
}
